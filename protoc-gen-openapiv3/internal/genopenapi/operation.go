package genopenapi

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/types/descriptorpb"
)

// statusSchemaName is the component name we use for the auto-injected
// google.rpc.Status default error response schema.
const statusSchemaName = "google.rpc.Status"

// httpBodyFQMN is the fully-qualified name of google.api.HttpBody, whose
// contents the runtime writes as raw bytes rather than as JSON.
const httpBodyFQMN = ".google.api.HttpBody"

// buildOperation produces an OpenAPI Operation for one HTTP binding of an
// RPC method, registering any referenced schemas with the schema builder.
// `tag` is the name of the service's tag, used as the operation's default tag.
//
// `bindingIdx` disambiguates operationId when a method has multiple bindings;
// the first binding gets the bare ID, subsequent bindings append `_<idx>`.
// `pathParams` is the synthetic OpenAPI path parameter list produced by
// convertPathTemplate; it may be longer than binding.PathParams when a
// single proto field expanded into multiple wildcards.
func buildOperation(b *schemaBuilder, svc *descriptor.Service, tag string, m *descriptor.Method, binding *descriptor.Binding, bindingIdx int, pathParams []pathParam) (*Operation, error) {
	summary, description := splitSummaryDescription(methodComments(m))

	op := &Operation{
		Summary:     summary,
		Description: description,
		OperationID: operationID(svc, m, bindingIdx),
		Tags:        []string{tag},
		Deprecated:  methodDeprecated(m),
	}

	op.Parameters = buildParameters(b, m, binding, pathParams)

	if needsRequestBody(binding.HTTPMethod, b.reg.IsAllowDeleteBody()) && binding.Body != nil {
		op.RequestBody = buildRequestBody(b, m, binding)
	}

	op.Responses = buildResponses(b, m, binding)
	if o, ok := methodOperationAnnotation(m); ok {
		b.linkScope = fmt.Sprintf("openapiv3 operation %s.%s", svc.GetName(), m.GetName())
		if err := applyOperationOverride(op, o, b.doc.Components.Parameters, b.doc.Components.Examples); err != nil {
			return nil, fmt.Errorf("openapiv3 operation %s.%s: %w", svc.GetName(), m.GetName(), err)
		}
		if err := applyResponseOverrides(b, op.Responses, o.GetResponses()); err != nil {
			return nil, fmt.Errorf("openapiv3 operation %s.%s: %w", svc.GetName(), m.GetName(), err)
		}
		if rb := o.GetRequestBody(); rb != nil {
			if err := applyRequestBodyOverride(b, m, op, rb); err != nil {
				return nil, fmt.Errorf("openapiv3 operation %s.%s: %w", svc.GetName(), m.GetName(), err)
			}
		}
		callbacks, err := buildCallbacks(b, o.GetCallbacks())
		if err != nil {
			return nil, fmt.Errorf("openapiv3 operation %s.%s: %w", svc.GetName(), m.GetName(), err)
		}
		op.Callbacks = callbacks
		if o.GetOperationId() != "" && bindingIdx > 0 {
			// Suffix additional bindings like the default ID so the
			// operationId stays unique.
			op.OperationID = fmt.Sprintf("%s_%d", op.OperationID, bindingIdx)
		}
	}
	return op, nil
}

// buildParameters returns the path and query parameters for an operation.
// Body fields are excluded; path-bound fields are emitted as `in: path` and
// everything else from the request type is emitted as `in: query`.
//
// Path parameters are driven by `pathParams` (the synthetic OpenAPI list from
// convertPathTemplate) rather than by `binding.PathParams` directly, so a
// single proto field that expanded into multiple URL wildcards yields one
// OpenAPI parameter per wildcard. The proto field is looked up via the
// dotted name on each pathParam so the schema, comments, and deprecation
// flag come from the original descriptor.
func buildParameters(b *schemaBuilder, m *descriptor.Method, binding *descriptor.Binding, pathParams []pathParam) []*ParameterRef {
	var params []*ParameterRef

	byField := make(map[string]descriptor.Parameter, len(binding.PathParams))
	for _, p := range binding.PathParams {
		byField[p.FieldPath.String()] = p
	}

	for _, pp := range pathParams {
		proto, ok := byField[pp.fieldName]
		if !ok {
			// Should not happen: the path template referenced a field that
			// the binding did not record. Emit an open string parameter so
			// the operation is at least syntactically valid.
			params = append(params, &ParameterRef{Value: &Parameter{
				Name:     pp.openAPIName,
				In:       "path",
				Required: true,
				Schema:   &SchemaOrRef{Value: &Schema{Type: SchemaType{"string"}}},
			}})
			grpclog.Infof("unexpected path parameter not found in binding: %q", pp.fieldName)
			continue
		}
		param := &Parameter{
			Name:       pp.openAPIName,
			In:         "path",
			Required:   true,
			Schema:     b.fieldSchema(proto.Target),
			Deprecated: fieldDeprecated(proto.Target),
		}
		if desc := fieldComments(b.reg, proto.Target); desc != "" {
			param.Description = desc
		}
		scope := wholeFieldValue
		if pp.partial {
			scope = partialFieldValue
		}
		applyParameterAnnotation(param, proto.Target, scope)
		params = append(params, &ParameterRef{Value: param})
	}

	if m.RequestType == nil {
		return params
	}
	var bodyPath descriptor.FieldPath
	if binding.Body != nil {
		bodyPath = binding.Body.FieldPath
		if len(bodyPath) == 0 {
			return params // body="*"
		}
	}
	cycle := make(queryCycleChecker)
	for _, field := range m.RequestType.Fields {
		if !isVisible(fieldVisibility(field), b.reg) {
			// Field is hidden by visibility rules, skip.
			continue
		}
		if isPathParam(field, binding.PathParams) {
			// Already handled as a path parameter, skip.
			continue
		}
		if isPathSameOneof(field, binding.PathParams) {
			// Another member of this oneof is already set, skip.
			continue
		}
		params = append(params, b.queryParameters(field, "", false, subPathParams(field.GetName(), binding.PathParams), bodyPath, cycle)...)
	}
	return params
}

// queryParameters expands a single request field into one or more query
// parameters:
//
//   - Scalars, enums, well-known types, and repeated scalars/enums/WKTs
//     produce a single parameter using the field's own schema (repeated
//     scalars become an array-typed parameter, matching the runtime's
//     `?tag=a&tag=b` form).
//   - Non-WKT message fields recurse into their own fields with a dotted
//     prefix ("filter.kind", "filter.range.start", ...).
//   - Map fields emit a single parameter named `<name>[<keyType>]`,
//     matching the runtime's `?labels[foo]=bar` form; see mapQueryParameter.
//   - Repeated messages are skipped — they have no natural query-string
//     representation.
//
// A message that contains itself, directly or through other messages, has no
// complete list of parameters. Each message is expanded once per path: a field
// that leads back to a message being expanded is left out and a log line is
// emitted. Truncating beats failing because a partially-flattened spec is
// still useful.
//
// parentDeprecated propagates deprecation from an ancestor field: if a
// message-typed field is deprecated, all flattened child parameters inherit
// the flag even if the nested fields themselves are not marked deprecated.
//
// Unlike deprecation, google.api.field_behavior = REQUIRED is not inherited:
// only the field's own annotation is considered, matching protoc-gen-openapiv2 behavior
//
// pathParams are the path parameters nested under field, relative to field's
// message (see subPathParams). Nested fields bound to one of them are already
// emitted as path parameters, so they are skipped.
func (b *schemaBuilder) queryParameters(field *descriptor.Field, prefix string, parentDeprecated bool, pathParams []descriptor.Parameter, bodyPath descriptor.FieldPath, cycle queryCycleChecker) []*ParameterRef {
	// Follow the body path only through its own branch. Siblings remain
	// query parameters unless they belong to the same oneof.
	if len(bodyPath) > 0 {
		switch {
		case sameOneof(field, bodyPath[0].Target):
			return nil
		case field != bodyPath[0].Target:
			bodyPath = nil
		case len(bodyPath) == 1 || field.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED || isQueryValueMessage(field.GetTypeName()):
			return nil
		default:
			bodyPath = bodyPath[1:]
		}
	}

	name := prefix + jsonName(field)
	ann, _ := fieldSchemaAnnotation(field)
	deprecated := parentDeprecated || fieldDeprecated(field) || ann.GetDeprecated()

	if isMessageField(field) && !isQueryValueMessage(field.GetTypeName()) {
		// A message the runtime can't read from a single query value: a
		// non-WKT message, or google.protobuf.Any or ListValue. The runtime
		// sets their fields one by one instead ("detail.typeUrl",
		// "tags.values"), so treat them like any other message. Distinguish
		// maps, repeated messages, and regular nested messages. An
		// unresolved message falls through to the single-parameter path so
		// the operation stays syntactically valid.
		msg, err := b.reg.LookupMsg("", field.GetTypeName())
		switch {
		case err != nil:
			grpclog.Infof("protoc-gen-openapiv3: cannot resolve message %q for query parameter %q: %v; emitting opaque parameter",
				field.GetTypeName(), name, err)
		case msg.GetOptions().GetMapEntry():
			// Map fields: emit a single parameter using the runtime's
			// `name[key]` form, where the bracketed token documents the
			// expected key type. The parameter's schema is the map value's
			// schema. Unsupported key types (float, double, bytes) are
			// dropped with a log line — the runtime can't key URLs by them.
			return mapQueryParameter(b, field, name, deprecated, msg)
		case field.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED:
			// Repeated messages cannot be naturally represented in a query string.
			return nil
		default:
			if !cycle.enter(msg.FQMN()) {
				grpclog.Infof("protoc-gen-openapiv3: query parameter %q is a recursive use of %s; skipping",
					name, msg.FQMN())
				return nil
			}
			defer cycle.leave(msg.FQMN())
			var out []*ParameterRef
			for _, nested := range msg.Fields {
				if !isVisible(fieldVisibility(nested), b.reg) {
					// Field is hidden by visibility rules, skip.
					continue
				}
				if isPathParam(nested, pathParams) {
					// Already handled as a path parameter, skip.
					continue
				}
				if isPathSameOneof(nested, pathParams) {
					// Another member of this oneof is a path parameter, skip.
					continue
				}
				out = append(out, b.queryParameters(nested, name+".", deprecated, subPathParams(nested.GetName(), pathParams), bodyPath, cycle)...)
			}
			return out
		}
	}

	// A single query value would replace the whole message, including
	// any field set from the path. The runtime ignores such a value.
	if len(pathParams) > 0 {
		return nil
	}

	param := &Parameter{
		Name:   name,
		In:     "query",
		Schema: b.queryValueSchema(field),
	}
	if desc := fieldComments(b.reg, field); desc != "" {
		param.Description = desc
	}
	if hasFieldBehavior(field, annotations.FieldBehavior_REQUIRED) {
		param.Required = true
	}
	if deprecated {
		param.Deprecated = true
	}
	scope := wholeFieldValue
	if isTextQueryMessage(field.GetTypeName()) {
		scope = partialFieldValue
	}
	applyParameterAnnotation(param, field, scope)
	return []*ParameterRef{{Value: param}}
}

// mapQueryParameter constructs a single query parameter for a proto map
// field. The parameter name is `<jsonName>[<keyType>]`, matching the
// `name[key]` URL form the runtime parses (see
// runtime.PopulateQueryParameters — any real key is accepted between the
// brackets; the token in the spec just documents the expected key type).
// The parameter schema is the map value's schema.
//
// Unsupported key types — float, double, bytes — are dropped with a log
// line: the runtime can't key URL parameters by them. So are maps whose
// values are messages the runtime can't read from a query value.
func mapQueryParameter(b *schemaBuilder, field *descriptor.Field, name string, deprecated bool, entry *descriptor.Message) []*ParameterRef {
	var keyField, valueField *descriptor.Field
	for _, f := range entry.Fields {
		switch f.GetNumber() {
		case 1:
			keyField = f
		case 2:
			valueField = f
		}
	}
	if keyField == nil || valueField == nil {
		return nil
	}
	if valueField.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE && !isQueryValueMessage(valueField.GetTypeName()) {
		grpclog.Infof("protoc-gen-openapiv3: map query parameter %q has values of type %s, which cannot be read from a query string; skipping",
			name, valueField.GetTypeName())
		return nil
	}
	keyType, ok := queryMapKeyType(keyField.GetType())
	if !ok {
		grpclog.Infof("protoc-gen-openapiv3: map query parameter %q has unsupported key type %s; skipping",
			name, keyField.GetType())
		return nil
	}
	param := &Parameter{
		Name:   fmt.Sprintf("%s[%s]", name, keyType),
		In:     "query",
		Schema: b.queryValueSchema(valueField),
	}
	if desc := fieldComments(b.reg, field); desc != "" {
		param.Description = desc
	}
	if hasFieldBehavior(field, annotations.FieldBehavior_REQUIRED) {
		param.Required = true
	}
	if deprecated {
		param.Deprecated = true
	}
	scope := mapEntryValue
	if isTextQueryMessage(valueField.GetTypeName()) {
		scope = partialFieldValue
	}
	applyParameterAnnotation(param, field, scope)
	return []*ParameterRef{{Value: param}}
}

// parameterScope describes how the value of a parameter relates to the value
// of the field it was generated from.
type parameterScope int

const (
	// wholeFieldValue is a parameter with the same value and schema as the
	// field.
	wholeFieldValue parameterScope = iota
	// mapEntryValue is a parameter that holds one value of a map field.
	mapEntryValue
	// partialFieldValue is a parameter whose value differs from the field's: a
	// segment of a path template like {name=shelves/*}, or a message sent as
	// text (see isTextQueryMessage).
	partialFieldValue
)

// applyParameterAnnotation applies the openapiv3_field annotation of field to
// a path or query parameter generated from it. description and deprecated go on
// the parameter itself, and the other keywords on its schema as far as they
// describe the parameter's value: all of them for wholeFieldValue, the value
// validation keywords for mapEntryValue, and none for partialFieldValue.
func applyParameterAnnotation(param *Parameter, field *descriptor.Field, scope parameterScope) {
	ann, ok := fieldSchemaAnnotation(field)
	if !ok {
		return
	}
	if desc := ann.GetDescription(); desc != "" {
		param.Description = desc
	}
	param.Deprecated = param.Deprecated || ann.GetDeprecated()

	ann = withoutSchemaFields(checkedValidationAnnotation(field, ann), "deprecated")
	switch scope {
	case wholeFieldValue:
		param.Schema = withFieldAnnotation(param.Schema, field, ann)
	case mapEntryValue:
		param.Schema = withValueValidation(param.Schema, ann)
	}
}

// withFieldAnnotation returns the schema of field with the keywords of its
// openapiv3_field annotation applied. A $ref is wrapped in allOf if any of them
// can't sit next to it.
func withFieldAnnotation(schema *SchemaOrRef, field *descriptor.Field, ann *options.Schema) *SchemaOrRef {
	if schema.Ref != "" {
		if !annotationNeedsSchemaBody(ann) {
			return schema
		}
		wrapped := &Schema{AllOf: []*SchemaOrRef{{Ref: schema.Ref}}}
		applySchemaBodyOverride(wrapped, ann)
		applyValueValidation(wrapped, ann)
		return &SchemaOrRef{Value: wrapped}
	}
	applySchemaBodyOverride(schema.Value, ann)
	applyFieldValidation(schema.Value, field, ann)
	return schema
}

// annotatedFieldSchema returns the schema of a field that is a whole request
// or response body, with its openapiv3_field annotation applied. The
// annotation's description is left out, since it goes on the body itself.
func (b *schemaBuilder) annotatedFieldSchema(field *descriptor.Field, int64Type string) *SchemaOrRef {
	schema := b.fieldSchemaWithInt64Type(field, int64Type)
	ann, ok := fieldSchemaAnnotation(field)
	if !ok {
		return schema
	}
	return withFieldAnnotation(schema, field, checkedValidationAnnotation(field, ann))
}

// isTextQueryMessage reports whether the runtime expects text in place of
// the body schema: JSON for Struct and Value, or an empty value or {} for Empty.
func isTextQueryMessage(typeName string) bool {
	switch typeName {
	case ".google.protobuf.Struct", ".google.protobuf.Value", ".google.protobuf.Empty":
		return true
	}
	return false
}

// queryValueSchema returns the schema of a query parameter value for field.
// Messages sent as text (see isTextQueryMessage) are typed as strings.
func (b *schemaBuilder) queryValueSchema(field *descriptor.Field) *SchemaOrRef {
	if isTextQueryMessage(field.GetTypeName()) {
		schema := &SchemaOrRef{Value: &Schema{Type: SchemaType{"string"}}}
		if field.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
			schema = &SchemaOrRef{Value: &Schema{Type: SchemaType{"array"}, Items: schema}}
		}
		return schema
	}
	return b.fieldSchema(field)
}

// queryMapKeyType returns the JSON Schema type name used to document the
// expected key type of a map query parameter. float/double/bytes keys are
// intentionally unsupported: they don't survive round-tripping through a URL
// query string cleanly enough to be useful.
func queryMapKeyType(t descriptorpb.FieldDescriptorProto_Type) (string, bool) {
	switch t {
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		return "string", true
	case descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64,
		descriptorpb.FieldDescriptorProto_TYPE_UINT32,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return "integer", true
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		return "boolean", true
	}
	return "", false
}

// isQueryValueMessage reports whether the runtime can read a message of the
// given type from a single query value (see runtime.PopulateQueryParameters).
// It only parses well-known types, and not Any or ListValue.
func isQueryValueMessage(typeName string) bool {
	switch typeName {
	case ".google.protobuf.Any", ".google.protobuf.ListValue":
		return false
	}
	return wellKnownTypeSchema(typeName) != nil
}

// queryCycleChecker holds the messages being expanded on the current path
// while nested message fields are flattened into query parameters. The same
// message may appear in sibling branches, but not below itself: with two
// recursive fields, every further level would double the parameters.
type queryCycleChecker map[string]bool

// enter records a recursion into the named message. It returns false if the
// message is already being expanded on the current path.
func (c queryCycleChecker) enter(fqmn string) bool {
	if c[fqmn] {
		return false
	}
	c[fqmn] = true
	return true
}

func (c queryCycleChecker) leave(fqmn string) {
	delete(c, fqmn)
}

// buildRequestBody constructs the requestBody for a binding. There are two
// shapes:
//
//   - body="*": the body is the entire request message minus path parameters.
//     We synthesize an inline object schema rather than referencing the
//     request component, because the component still includes the path
//     fields. A well-known type has its own JSON form instead of an object
//     with one property per field, so it uses that schema.
//   - body="some_field": the body is just that field's type.
func buildRequestBody(b *schemaBuilder, m *descriptor.Method, binding *descriptor.Binding) *RequestBodyRef {
	if m.RequestType == nil {
		return nil
	}

	if len(binding.Body.FieldPath) == 0 {
		if wkt := wellKnownTypeSchema(m.RequestType.FQMN()); wkt != nil {
			return &RequestBodyRef{Value: &RequestBody{
				Content:  map[string]*MediaType{"application/json": {Schema: &SchemaOrRef{Value: wkt}}},
				Required: true,
			}}
		}
		// body="*": synthesize a body-only inline schema.
		bodySchema := &Schema{Type: SchemaType{"object"}}
		for _, field := range m.RequestType.Fields {
			if !isVisible(fieldVisibility(field), b.reg) {
				// Field is hidden by visibility rules, skip.
				continue
			}
			if b.fieldConsumedByPathParams(field, binding.PathParams) {
				continue
			}
			if isPathSameOneof(field, binding.PathParams) {
				// Another member of this oneof is a path parameter, skip.
				continue
			}
			b.addProperty(bodySchema, field)
		}
		return &RequestBodyRef{Value: &RequestBody{
			Content:  map[string]*MediaType{"application/json": {Schema: &SchemaOrRef{Value: bodySchema}}},
			Required: true,
		}}
	}

	// body="field_name": the body is the type of that single field.
	bodyField := binding.Body.FieldPath[len(binding.Body.FieldPath)-1].Target
	desc := fieldComments(b.reg, bodyField)
	if ann, _ := fieldSchemaAnnotation(bodyField); ann.GetDescription() != "" {
		desc = ann.GetDescription()
	}
	return &RequestBodyRef{Value: &RequestBody{
		Description: desc,
		Content:     map[string]*MediaType{"application/json": {Schema: b.annotatedFieldSchema(bodyField, "string")}},
		Required:    true,
	}}
}

// buildResponses constructs the responses map for an RPC: a 200 with the
// response message schema, and (unless disabled) a default google.rpc.Status
// error response.
//
// RPCs returning google.protobuf.Empty get a 200 with an empty object
// schema rather than the HTTP-conventional 204 No Content. The grpc-gateway
// runtime writes `{}` on success regardless of the response type, so the
// spec has to match that or generated clients will reject valid responses.
func buildResponses(b *schemaBuilder, m *descriptor.Method, binding *descriptor.Binding) *Responses {
	resp := NewResponses()

	if m.ResponseType != nil {
		desc := messageComments(b.reg, m.ResponseType)
		if desc == "" {
			desc = "A successful response."
		}
		var bodyField *descriptor.Field
		if binding.ResponseBody != nil && len(binding.ResponseBody.FieldPath) > 0 {
			bodyField = binding.ResponseBody.FieldPath[len(binding.ResponseBody.FieldPath)-1].Target
			if ann, _ := fieldSchemaAnnotation(bodyField); ann.GetDescription() != "" {
				desc = ann.GetDescription()
			}
		}
		if isHTTPBodyResponse(m, binding) {
			// The runtime writes the data of a google.api.HttpBody as the
			// raw response body, with its content_type as the Content-Type,
			// both for a single response and for each message of a stream.
			// The body can be of any media type and has no JSON schema.
			resp.Codes["200"] = &ResponseRef{Value: &Response{
				Description: desc,
				Content:     map[string]*MediaType{"*/*": {}},
			}}
		} else {
			var schema *SchemaOrRef
			if bodyField != nil {
				schema = b.annotatedFieldSchema(bodyField, "integer")
			} else if wkt := wellKnownTypeSchema(m.ResponseType.FQMN()); wkt != nil {
				schema = &SchemaOrRef{Value: wkt}
			} else {
				b.ensureMessageSchema(m.ResponseType)
				schema = NewSchemaRef(schemaName(m.ResponseType.FQMN()))
			}
			if m.GetServerStreaming() {
				desc += " (streaming responses)"
				schema = streamResultSchema(b, m, schema)
			}
			resp.Codes["200"] = &ResponseRef{Value: NewResponse(desc).WithJSONSchema(schema)}
		}
	}

	if !b.reg.GetDisableDefaultErrors() {
		ensureStatusSchema(b.doc)
		resp.Default = &ResponseRef{Value: NewResponse("An unexpected error response.").WithJSONSchema(NewSchemaRef(statusSchemaName))}
	}
	return resp
}

// isHTTPBodyResponse reports whether the response body of a binding is a
// google.api.HttpBody: the field selected by response_body if there is one,
// the response message otherwise. A repeated HttpBody field is not, since the
// runtime writes it as a JSON array.
func isHTTPBodyResponse(m *descriptor.Method, binding *descriptor.Binding) bool {
	if binding.ResponseBody == nil || len(binding.ResponseBody.FieldPath) == 0 {
		return m.ResponseType.FQMN() == httpBodyFQMN
	}
	field := binding.ResponseBody.FieldPath[len(binding.ResponseBody.FieldPath)-1].Target
	return field.GetTypeName() == httpBodyFQMN &&
		field.GetLabel() != descriptorpb.FieldDescriptorProto_LABEL_REPEATED
}

// applyResponseOverrides adds the responses declared on an openapiv3_operation
// annotation. An annotated key replaces the generated response for that key,
// so "default" swaps out the google.rpc.Status error response and "200" the
// success response. An entry either sets ref, naming an entry of the
// document's components.responses, or describes the response inline.
func applyResponseOverrides(b *schemaBuilder, resp *Responses, overrides map[string]*options.Response) error {
	if len(overrides) == 0 {
		return nil
	}
	codes := make([]string, 0, len(overrides))
	for code := range overrides {
		codes = append(codes, code)
	}
	// Sorted so errors and schema registration don't depend on map order.
	sort.Strings(codes)
	for _, code := range codes {
		r, err := buildAnnotatedResponse(b, code, overrides[code])
		if err != nil {
			return err
		}
		if code == "default" {
			resp.Default = r
			continue
		}
		resp.Codes[code] = r
	}
	return nil
}

func buildAnnotatedResponse(b *schemaBuilder, code string, o *options.Response) (*ResponseRef, error) {
	if !validResponseCode(code) {
		return nil, fmt.Errorf("responses: key %q must be an HTTP status code like \"404\", a range like \"4XX\" or \"default\"", code)
	}
	label := fmt.Sprintf("responses[%q]", code)
	if name := o.GetRef(); name != "" {
		if responseSetsInlineFields(o) {
			return nil, fmt.Errorf("%s: ref %q can't be combined with other fields", label, name)
		}
		if b.doc.Components.Responses[name] == nil {
			return nil, fmt.Errorf("%s: references undeclared component response %q; add it to openapiv3_document.components.responses", label, name)
		}
		return &ResponseRef{Ref: "#/components/responses/" + name}, nil
	}
	r, err := convertResponse(b, label, o)
	if err != nil {
		return nil, err
	}
	return &ResponseRef{Value: r}, nil
}

// buildComponentResponses converts the reusable responses of a
// document-level Components annotation. Each entry is checked like an
// operation response and can't be a reference itself. Messages are resolved
// to schemas the same way, so they get a component schema even when no
// operation references the response.
func buildComponentResponses(b *schemaBuilder, responses map[string]*options.Response) (map[string]*Response, error) {
	if len(responses) == 0 {
		return nil, nil
	}
	out := make(map[string]*Response, len(responses))
	// Iterate in sorted order so that error messages and schema
	// registration are deterministic.
	for _, name := range slices.Sorted(maps.Keys(responses)) {
		label := fmt.Sprintf("responses[%q]", name)
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s: name may only contain letters, digits, \".\", \"-\" and \"_\"", label)
		}
		o := responses[name]
		if o.GetRef() != "" {
			return nil, fmt.Errorf("%s: ref is not allowed on a component response", label)
		}
		r, err := convertResponse(b, label, o)
		if err != nil {
			return nil, err
		}
		out[name] = r
	}
	return out, nil
}

// responseSetsInlineFields reports whether o sets any field besides ref.
func responseSetsInlineFields(o *options.Response) bool {
	return o.GetDescription() != "" || len(o.GetMessages()) > 0 || len(o.GetHeaders()) > 0 || len(o.GetLinks()) > 0
}

// convertResponse converts a single inline response. Description is
// required. `label` prefixes error messages, for example `responses["404"]`.
func convertResponse(b *schemaBuilder, label string, o *options.Response) (*Response, error) {
	if o.GetDescription() == "" {
		return nil, fmt.Errorf("%s: description is required", label)
	}
	r := NewResponse(o.GetDescription())
	headers, err := convertResponseHeaders(label, o.GetHeaders(), b.doc.Components.Headers, b.doc.Components.Examples)
	if err != nil {
		return nil, err
	}
	r.Headers = headers
	links, err := convertResponseLinks(label, o.GetLinks(), b.doc.Components.Links)
	if err != nil {
		return nil, err
	}
	r.Links = links
	for _, name := range slices.Sorted(maps.Keys(links)) {
		if l := links[name].Value; l != nil {
			b.linkTargets = append(b.linkTargets, linkTarget{
				label:       fmt.Sprintf("%s: %s.links[%q]", b.linkScope, label, name),
				operationID: l.OperationID,
			})
		}
	}
	s, err := annotatedMessagesSchema(b, label, o.GetMessages())
	if err != nil {
		return nil, err
	}
	if s != nil {
		r.WithJSONSchema(s)
	}
	return r, nil
}

// annotatedMessagesSchema resolves the messages named in a response or
// request body annotation to a single schema: the message's own for one
// name, a oneOf for several, and nil for none.
func annotatedMessagesSchema(b *schemaBuilder, label string, names []string) (*SchemaOrRef, error) {
	var schemas []*SchemaOrRef
	for i, name := range names {
		s, err := annotatedMessageSchema(b, name)
		if err != nil {
			return nil, fmt.Errorf("%s.messages[%d]: %w", label, i, err)
		}
		schemas = append(schemas, s)
	}
	switch len(schemas) {
	case 0:
		return nil, nil
	case 1:
		return schemas[0], nil
	default:
		return &SchemaOrRef{Value: &Schema{OneOf: schemas}}, nil
	}
}

// applyRequestBodyOverride applies the request_body of an openapiv3_operation
// annotation to the request body generated for one binding. A ref replaces
// the body with a $ref to an entry of the document's
// components.request_bodies; otherwise description and messages replace the
// generated values. Bindings without a body are left alone, but the method
// must have at least one binding with a body.
func applyRequestBodyOverride(b *schemaBuilder, m *descriptor.Method, op *Operation, o *options.RequestBody) error {
	const label = "request_body"
	if op.RequestBody == nil {
		if methodHasRequestBody(b, m) {
			return nil
		}
		return fmt.Errorf("%s: the method has no request body; set body in its google.api.http rule", label)
	}
	if name := o.GetRef(); name != "" {
		if requestBodySetsInlineFields(o) {
			return fmt.Errorf("%s: ref %q can't be combined with other fields", label, name)
		}
		if b.doc.Components.RequestBodies[name] == nil {
			return fmt.Errorf("%s: references undeclared component request body %q; add it to openapiv3_document.components.request_bodies", label, name)
		}
		op.RequestBody = &RequestBodyRef{Ref: "#/components/requestBodies/" + name}
		return nil
	}
	s, err := annotatedMessagesSchema(b, label, o.GetMessages())
	if err != nil {
		return err
	}
	body := op.RequestBody.Value
	if v := o.GetDescription(); v != "" {
		body.Description = v
	}
	if s != nil {
		body.Content = map[string]*MediaType{"application/json": {Schema: s}}
	}
	return nil
}

// methodHasRequestBody reports whether any binding of m gets a request body.
func methodHasRequestBody(b *schemaBuilder, m *descriptor.Method) bool {
	if m.RequestType == nil {
		return false
	}
	for _, binding := range m.Bindings {
		if binding.Body != nil && needsRequestBody(binding.HTTPMethod, b.reg.IsAllowDeleteBody()) {
			return true
		}
	}
	return false
}

// buildComponentRequestBodies converts the reusable request bodies of a
// document-level Components annotation. An entry must name the messages its
// body holds, since there's no binding to derive a schema from, and can't be
// a reference itself.
func buildComponentRequestBodies(b *schemaBuilder, bodies map[string]*options.RequestBody) (map[string]*RequestBody, error) {
	if len(bodies) == 0 {
		return nil, nil
	}
	out := make(map[string]*RequestBody, len(bodies))
	// Sorted so errors and schema registration don't depend on map order.
	for _, name := range slices.Sorted(maps.Keys(bodies)) {
		label := fmt.Sprintf("request_bodies[%q]", name)
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s: name may only contain letters, digits, \".\", \"-\" and \"_\"", label)
		}
		o := bodies[name]
		if o.GetRef() != "" {
			return nil, fmt.Errorf("%s: ref is not allowed on a component request body", label)
		}
		body, err := convertRequestBody(b, label, o)
		if err != nil {
			return nil, err
		}
		out[name] = body
	}
	return out, nil
}

// convertRequestBody converts a request body that isn't derived from a
// binding, so it must name the messages it holds.
func convertRequestBody(b *schemaBuilder, label string, o *options.RequestBody) (*RequestBody, error) {
	if len(o.GetMessages()) == 0 {
		return nil, fmt.Errorf("%s: messages is required", label)
	}
	s, err := annotatedMessagesSchema(b, label, o.GetMessages())
	if err != nil {
		return nil, err
	}
	return &RequestBody{
		Description: o.GetDescription(),
		Content:     map[string]*MediaType{"application/json": {Schema: s}},
		Required:    true,
	}, nil
}

// buildCallbacks converts the callbacks of an operation annotation. A
// callback either sets ref, naming an entry of the document's
// components.callbacks, or lists its requests inline.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#operationCallbacks
func buildCallbacks(b *schemaBuilder, callbacks map[string]*options.Callback) (map[string]*CallbackRef, error) {
	if len(callbacks) == 0 {
		return nil, nil
	}
	out := make(map[string]*CallbackRef, len(callbacks))
	// Sorted so errors and schema registration don't depend on map order.
	for _, name := range slices.Sorted(maps.Keys(callbacks)) {
		label := fmt.Sprintf("callbacks[%q]", name)
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s: name may only contain letters, digits, \".\", \"-\" and \"_\"", label)
		}
		c := callbacks[name]
		if ref := c.GetRef(); ref != "" {
			if len(c.GetRequests()) > 0 {
				return nil, fmt.Errorf("%s: ref %q can't be combined with requests", label, ref)
			}
			if b.doc.Components.Callbacks[ref] == nil {
				return nil, fmt.Errorf("%s: references undeclared component callback %q; add it to openapiv3_document.components.callbacks", label, ref)
			}
			out[name] = &CallbackRef{Ref: "#/components/callbacks/" + ref}
			continue
		}
		v, err := convertCallback(b, label, c)
		if err != nil {
			return nil, err
		}
		out[name] = &CallbackRef{Value: v}
	}
	return out, nil
}

// buildComponentCallbacks converts the reusable callbacks of a
// document-level Components annotation. Each entry is checked like an
// operation callback and can't be a reference itself.
func buildComponentCallbacks(b *schemaBuilder, callbacks map[string]*options.Callback) (map[string]Callback, error) {
	if len(callbacks) == 0 {
		return nil, nil
	}
	out := make(map[string]Callback, len(callbacks))
	// Sorted so errors and schema registration don't depend on map order.
	for _, name := range slices.Sorted(maps.Keys(callbacks)) {
		label := fmt.Sprintf("callbacks[%q]", name)
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s: name may only contain letters, digits, \".\", \"-\" and \"_\"", label)
		}
		c := callbacks[name]
		if c.GetRef() != "" {
			return nil, fmt.Errorf("%s: ref is not allowed on a component callback", label)
		}
		v, err := convertCallback(b, label, c)
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

// convertCallback converts the requests of an inline callback into path
// items keyed by their runtime expression. Requests sharing an expression
// end up in one path item, so they need different methods.
func convertCallback(b *schemaBuilder, label string, c *options.Callback) (Callback, error) {
	if len(c.GetRequests()) == 0 {
		return nil, fmt.Errorf("%s: requests is required", label)
	}
	// Links in the callback responses are reported under the callback.
	scope := b.linkScope
	defer func() { b.linkScope = scope }()
	out := make(Callback)
	seen := make(map[string]bool)
	for i, r := range c.GetRequests() {
		rlabel := fmt.Sprintf("%s.requests[%d]", label, i)
		expr := r.GetExpression()
		if expr == "" {
			return nil, fmt.Errorf("%s: expression is required", rlabel)
		}
		if r.GetMethod() == "" {
			return nil, fmt.Errorf("%s: method is required", rlabel)
		}
		method := strings.ToUpper(r.GetMethod())
		if !isPathItemMethod(method) {
			return nil, fmt.Errorf("%s: method %q isn't one OpenAPI can describe", rlabel, r.GetMethod())
		}
		key := method + " " + expr
		if seen[key] {
			return nil, fmt.Errorf("%s: another request already uses %s %q", rlabel, method, expr)
		}
		seen[key] = true
		op := &Operation{
			Summary:     r.GetSummary(),
			Description: r.GetDescription(),
		}
		if rb := r.GetRequestBody(); rb != nil {
			body, err := callbackRequestBody(b, rlabel+".request_body", rb)
			if err != nil {
				return nil, err
			}
			op.RequestBody = body
		}
		if len(r.GetResponses()) > 0 {
			b.linkScope = fmt.Sprintf("%s: %s", scope, rlabel)
			op.Responses = NewResponses()
			if err := applyResponseOverrides(b, op.Responses, r.GetResponses()); err != nil {
				return nil, fmt.Errorf("%s.%w", rlabel, err)
			}
		}
		item := out[expr]
		if item == nil {
			item = &PathItem{}
			out[expr] = item
		}
		item.SetOperation(method, op)
	}
	return out, nil
}

// callbackRequestBody converts the request body of a callback request,
// either a ref to an entry of the document's components.request_bodies or
// an inline body naming its messages.
func callbackRequestBody(b *schemaBuilder, label string, o *options.RequestBody) (*RequestBodyRef, error) {
	if name := o.GetRef(); name != "" {
		if requestBodySetsInlineFields(o) {
			return nil, fmt.Errorf("%s: ref %q can't be combined with other fields", label, name)
		}
		if b.doc.Components.RequestBodies[name] == nil {
			return nil, fmt.Errorf("%s: references undeclared component request body %q; add it to openapiv3_document.components.request_bodies", label, name)
		}
		return &RequestBodyRef{Ref: "#/components/requestBodies/" + name}, nil
	}
	body, err := convertRequestBody(b, label, o)
	if err != nil {
		return nil, err
	}
	return &RequestBodyRef{Value: body}, nil
}

// requestBodySetsInlineFields reports whether o sets any field besides ref.
func requestBodySetsInlineFields(o *options.RequestBody) bool {
	return o.GetDescription() != "" || len(o.GetMessages()) > 0
}

// annotatedMessageSchema resolves a message named in a response annotation to
// a schema, registering the component schema when needed.
func annotatedMessageSchema(b *schemaBuilder, name string) (*SchemaOrRef, error) {
	fqmn := "." + strings.TrimPrefix(name, ".")
	if fqmn == "." {
		return nil, fmt.Errorf("message name is empty")
	}
	if fqmn == "."+statusSchemaName {
		// google.rpc.Status may not be in the registry; use the same
		// built-in schema as the generated error responses.
		ensureStatusSchema(b.doc)
		return NewSchemaRef(statusSchemaName), nil
	}
	if wkt := wellKnownTypeSchema(fqmn); wkt != nil {
		return &SchemaOrRef{Value: wkt}, nil
	}
	msg, err := b.reg.LookupMsg("", fqmn)
	if err != nil {
		return nil, fmt.Errorf("unknown message %q", name)
	}
	if msg.GetOptions().GetMapEntry() {
		return nil, fmt.Errorf("%q is a map entry, not a message", name)
	}
	b.ensureMessageSchema(msg)
	return NewSchemaRef(schemaName(msg.FQMN())), nil
}

// validResponseCode reports whether key is a valid Responses object key:
// "default", a three digit status code or a range such as "4XX".
func validResponseCode(key string) bool {
	if key == "default" {
		return true
	}
	if len(key) != 3 || key[0] < '1' || key[0] > '5' {
		return false
	}
	if key[1:] == "XX" {
		return true
	}
	return key[1] >= '0' && key[1] <= '9' && key[2] >= '0' && key[2] <= '9'
}

// streamResultSchema wraps the per-message schema of a server-streaming
// method in the envelope the runtime writes for each chunk (see
// runtime.ForwardResponseStream): every message arrives as
// {"result": <message>}, and an error part-way through the stream arrives
// as {"error": <google.rpc.Status>}. The error property is left out when
// default errors are disabled, since a custom error handler is then in use.
//
// google.api.HttpBody streams are written as raw bytes without the
// envelope, so callers must not wrap them.
func streamResultSchema(b *schemaBuilder, m *descriptor.Method, result *SchemaOrRef) *SchemaOrRef {
	props := map[string]*SchemaOrRef{"result": result}
	if !b.reg.GetDisableDefaultErrors() {
		ensureStatusSchema(b.doc)
		props["error"] = NewSchemaRef(statusSchemaName)
	}
	return &SchemaOrRef{Value: &Schema{
		Type:       SchemaType{"object"},
		Title:      "Stream result of " + schemaName(m.ResponseType.FQMN()),
		Properties: props,
	}}
}

// ensureStatusSchema makes sure the google.rpc.Status component schema is
// present.
func ensureStatusSchema(doc *Document) {
	if _, ok := doc.Components.Schemas[statusSchemaName]; ok {
		return
	}
	t := true
	doc.Components.Schemas[statusSchemaName] = &SchemaOrRef{Value: &Schema{
		Type:        SchemaType{"object"},
		Description: "The Status type defines a logical error model suitable for different programming environments.",
		Properties: map[string]*SchemaOrRef{
			"code": {Value: &Schema{
				Type:        SchemaType{"integer"},
				Format:      "int32",
				Description: "The status code, which should be an enum value of google.rpc.Code.",
			}},
			"message": {Value: &Schema{
				Type:        SchemaType{"string"},
				Description: "A developer-facing error message.",
			}},
			"details": {Value: &Schema{
				Type:        SchemaType{"array"},
				Description: "A list of messages that carry the error details.",
				Items: &SchemaOrRef{Value: &Schema{
					Type: SchemaType{"object"},
					Properties: map[string]*SchemaOrRef{
						"@type": {Value: &Schema{Type: SchemaType{"string"}}},
					},
					AdditionalProperties: &AdditionalProperties{Bool: &t},
				}},
			}},
		},
	}}
}

// operationID returns the OpenAPI operationId for a method binding. We use
// "<Service>_<Method>" with a numeric suffix on bindings beyond the first.
func operationID(svc *descriptor.Service, m *descriptor.Method, bindingIdx int) string {
	id := fmt.Sprintf("%s_%s", svc.GetName(), m.GetName())
	if bindingIdx > 0 {
		id = fmt.Sprintf("%s_%d", id, bindingIdx)
	}
	return id
}

// needsRequestBody reports whether a binding with the given HTTP method gets
// a request body. DELETE only does when allow_delete_body is set.
func needsRequestBody(method string, allowDeleteBody bool) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	case http.MethodDelete:
		return allowDeleteBody
	}
	return false
}

// isPathParam reports whether field is bound to one of params, which are
// relative to field's message. A longer path such as "parent.id" can have the
// same target as "id" when a message contains itself, so it doesn't count.
func isPathParam(field *descriptor.Field, params []descriptor.Parameter) bool {
	for _, p := range params {
		if p.Target == field && len(p.FieldPath) == 1 {
			return true
		}
	}
	return false
}

// isPathSameOneof reports whether another member of field's oneof is bound to
// one of the path parameters. Only one member of a oneof can be set, so the
// runtime rejects the others as query parameters and in a body: "*" request.
func isPathSameOneof(field *descriptor.Field, params []descriptor.Parameter) bool {
	for _, p := range params {
		if len(p.FieldPath) > 0 && sameOneof(field, p.FieldPath[0].Target) {
			return true
		}
	}
	return false
}

// sameOneof reports whether a and b are different members of the same oneof.
// Proto3 optional fields each have their own synthetic oneof, so they never
// match another field.
func sameOneof(a, b *descriptor.Field) bool {
	return b != nil && a != b && a.OneofIndex != nil && b.OneofIndex != nil &&
		a.Message == b.Message && a.GetOneofIndex() == b.GetOneofIndex()
}

// subPathParams returns the path parameters nested under the given field name,
// with the leading field-path component stripped so they are expressed
// relative to that field.
func subPathParams(fieldName string, params []descriptor.Parameter) []descriptor.Parameter {
	var inner []descriptor.Parameter
	for _, p := range params {
		if len(p.FieldPath) > 1 && p.FieldPath[0].Name == fieldName {
			inner = append(inner, descriptor.Parameter{
				FieldPath: p.FieldPath[1:],
				Target:    p.Target,
				Method:    p.Method,
			})
		}
	}
	return inner
}

func (b *schemaBuilder) fieldConsumedByPathParams(field *descriptor.Field, params []descriptor.Parameter) bool {
	if isPathParam(field, params) {
		return true
	}
	if !isMessageField(field) ||
		field.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		return false
	}
	sub := subPathParams(field.GetName(), params)
	if len(sub) == 0 {
		return false
	}
	msg, err := b.reg.LookupMsg("", field.GetTypeName())
	if err != nil || len(msg.Fields) == 0 {
		return false
	}
	for _, f := range msg.Fields {
		if !b.fieldConsumedByPathParams(f, sub) {
			return false
		}
	}
	return true
}
