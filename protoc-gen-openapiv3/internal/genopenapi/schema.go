package genopenapi

import (
	"slices"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// schemaBuilder owns the in-progress component schema set for one document.
// Construction is intentionally lazy: schemas are only added when something
// references them, transitively from RPC request/response types. We never
// emit unreferenced messages.
type schemaBuilder struct {
	reg *descriptor.Registry
	doc *Document
	// linkScope prefixes the errors of link targets recorded while it is
	// set, for example "openapiv3 operation FooService.Get".
	linkScope string
	// linkTargets are the operationIds that inline response links point
	// at. They're checked once every operation of the document is known.
	linkTargets []linkTarget
}

// linkTarget remembers the operationId a link points at, deferred for
// validation after all operations are built.
type linkTarget struct {
	label       string
	operationID string
}

func newSchemaBuilder(reg *descriptor.Registry, doc *Document) *schemaBuilder {
	return &schemaBuilder{
		reg: reg,
		doc: doc,
	}
}

// fieldSchema returns the schema (or $ref) describing the given proto field's
// type. For repeated fields it produces an array; for map entries it produces
// an object with additionalProperties; for messages and enums it produces a
// $ref into components and ensures the referenced schema is generated.
func (b *schemaBuilder) fieldSchema(field *descriptor.Field) *SchemaOrRef {
	return b.fieldSchemaWithInt64Type(field, "string")
}

// JSONPb writes 64-bit integers as strings inside messages and as numbers
// in a selected response_body, including list elements and map values.
func (b *schemaBuilder) fieldSchemaWithInt64Type(field *descriptor.Field, int64Type string) *SchemaOrRef {
	if field.GetLabel() != descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		return b.scalarOrRef(field, int64Type)
	}
	// Map fields are repeated synthetic messages with map_entry=true. Resolve
	// the message once: a hit on map_entry takes the map path, a hit on a
	// regular message hands the resolved descriptor to scalarOrRef so it does
	// not have to look it up again, and a miss emits an open-object array
	// directly (avoiding a redundant lookup in scalarOrRef).
	if isMessageField(field) {
		msg, err := b.reg.LookupMsg("", field.GetTypeName())
		if err != nil {
			grpclog.Infof("protoc-gen-openapiv3: cannot resolve message %q for repeated field %q: %v; emitting open object array",
				field.GetTypeName(), field.GetName(), err)
			return &SchemaOrRef{
				Value: &Schema{
					Type:  SchemaType{"array"},
					Items: &SchemaOrRef{Value: &Schema{Type: SchemaType{"object"}}},
				},
			}
		}
		if msg.GetOptions().GetMapEntry() {
			return b.mapSchema(msg, int64Type)
		}
		return &SchemaOrRef{
			Value: &Schema{
				Type:  SchemaType{"array"},
				Items: b.messageRef(msg),
			},
		}
	}
	return &SchemaOrRef{
		Value: &Schema{
			Type:  SchemaType{"array"},
			Items: b.scalarOrRef(field, int64Type),
		},
	}
}

// isMessageField reports whether the values of field are messages. A proto2
// group only differs from a message field in its binary encoding.
func isMessageField(field *descriptor.Field) bool {
	switch field.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE,
		descriptorpb.FieldDescriptorProto_TYPE_GROUP:
		return true
	}
	return false
}

// messageRef returns a $ref to the given message's component schema, ensuring
// the component is generated. Well-known types are inlined instead.
func (b *schemaBuilder) messageRef(msg *descriptor.Message) *SchemaOrRef {
	if wkt := wellKnownTypeSchema(msg.FQMN()); wkt != nil {
		return &SchemaOrRef{Value: wkt}
	}
	b.ensureMessageSchema(msg)
	return NewSchemaRef(schemaName(msg.FQMN()))
}

// mapSchema returns the additionalProperties schema for a proto map field.
// Map entries are messages with two fields:
// key (1) and value (2); the value field's type drives additionalProperties.
func (b *schemaBuilder) mapSchema(msg *descriptor.Message, int64Type string) *SchemaOrRef {
	var valueField *descriptor.Field
	for _, f := range msg.Fields {
		if f.GetNumber() == 2 {
			valueField = f
			break
		}
	}
	if valueField == nil {
		// Should not happen per the proto spec, but emit an open object
		// rather than nil which would produce invalid OpenAPI.
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"object"}}}
	}
	return &SchemaOrRef{
		Value: &Schema{
			Type: SchemaType{"object"},
			AdditionalProperties: &AdditionalProperties{
				Schema: b.scalarOrRef(valueField, int64Type),
			},
		},
	}
}

// scalarOrRef produces the schema for a non-repeated field type. Message and
// enum types resolve to $refs into components; everything else is an inline
// scalar schema.
func (b *schemaBuilder) scalarOrRef(field *descriptor.Field, int64Type string) *SchemaOrRef {
	switch field.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"string"}}}
	case descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED32:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"integer"}, Format: "int32"}}
	case descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{int64Type}, Format: "int64"}}
	case descriptorpb.FieldDescriptorProto_TYPE_UINT32,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED32:
		// OpenAPI has no "uint32" format; int64 is the narrowest that
		// covers the full uint32 range.
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"integer"}, Format: "int64"}}
	case descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{int64Type}, Format: "uint64"}}
	case descriptorpb.FieldDescriptorProto_TYPE_FLOAT:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"number"}, Format: "float"}}
	case descriptorpb.FieldDescriptorProto_TYPE_DOUBLE:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"number"}, Format: "double"}}
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"boolean"}}}
	case descriptorpb.FieldDescriptorProto_TYPE_BYTES:
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"string"}, Format: "byte"}}
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE,
		descriptorpb.FieldDescriptorProto_TYPE_GROUP:
		// Well-known types are inlined; everything else is referenced.
		if wkt := wellKnownTypeSchema(field.GetTypeName()); wkt != nil {
			return &SchemaOrRef{Value: wkt}
		}
		msg, err := b.reg.LookupMsg("", field.GetTypeName())
		if err != nil {
			grpclog.Infof("protoc-gen-openapiv3: cannot resolve message %q for field %q: %v; emitting open object",
				field.GetTypeName(), field.GetName(), err)
			return &SchemaOrRef{Value: &Schema{Type: SchemaType{"object"}}}
		}
		b.ensureMessageSchema(msg)
		return NewSchemaRef(schemaName(msg.FQMN()))
	case descriptorpb.FieldDescriptorProto_TYPE_ENUM:
		// google.protobuf.NullValue is an enum, but protojson writes it as
		// a JSON null rather than as its value name.
		if wkt := wellKnownTypeSchema(field.GetTypeName()); wkt != nil {
			return &SchemaOrRef{Value: wkt}
		}
		enum, err := b.reg.LookupEnum("", field.GetTypeName())
		if err != nil {
			grpclog.Infof("protoc-gen-openapiv3: cannot resolve enum %q for field %q: %v; emitting plain string",
				field.GetTypeName(), field.GetName(), err)
			return &SchemaOrRef{Value: &Schema{Type: SchemaType{"string"}}}
		}
		b.ensureEnumSchema(enum)
		return NewSchemaRef(schemaName(enum.FQEN()))
	default:
		// Fall back to a string value on unhandled field types
		return &SchemaOrRef{Value: &Schema{Type: SchemaType{"string"}}}
	}
}

// ensureMessageSchema generates a component schema for the given message if
// it has not already been emitted. Map-entry messages are skipped.
func (b *schemaBuilder) ensureMessageSchema(msg *descriptor.Message) {
	if msg.GetOptions().GetMapEntry() {
		// Map entries are handled separately
		return
	}
	name := schemaName(msg.FQMN())
	if _, exists := b.doc.Components.Schemas[name]; exists {
		// Message already in schema, skip
		return
	}
	if name == statusSchemaName {
		// The error responses use a built-in schema for google.rpc.Status. Use
		// it here too, so the component doesn't depend on which one comes
		// first and the files of an API can be merged.
		ensureStatusSchema(b.doc)
		return
	}

	// Reserve the slot up front so cycles terminate: when a nested field
	// recurses into a message we're already building, the exists check
	// above short-circuits instead of looping.
	schema := &Schema{
		Type:       SchemaType{"object"},
		Deprecated: messageDeprecated(msg),
	}
	if desc := messageComments(b.reg, msg); desc != "" {
		schema.Description = desc
	}
	if ann, ok := messageSchemaAnnotation(msg); ok {
		applyMessageSchemaOverride(schema, ann)
	}
	b.doc.Components.Schemas[name] = &SchemaOrRef{Value: schema}

	// Partition fields into oneof groups and regular fields. Synthetic
	// proto3-optional oneofs are treated as regular fields.
	regular, oneofs := splitOneofs(msg)

	total := len(regular)
	for _, g := range oneofs {
		total += len(g.fields)
	}
	if total > 0 {
		schema.Properties = make(map[string]*SchemaOrRef, total)
	}
	for _, field := range regular {
		if !isVisible(fieldVisibility(field), b.reg) {
			// Field is hidden by visibility rules, skip.
			continue
		}
		b.addProperty(schema, field)
	}
	for _, g := range oneofs {
		for _, field := range g.fields {
			if !isVisible(fieldVisibility(field), b.reg) {
				// Field is hidden by visibility rules, skip.
				continue
			}
			b.addProperty(schema, field)
		}
	}

	// Each proto oneof group constrains its fields to "at most one set"
	// (proto3 oneof allows zero or one). Encode that as a JSON Schema
	// `oneOf` whose options are:
	//
	//   1. a "none of the fields are set" guard, expressed as
	//      {type: object, not: {anyOf: [{required: F1}, ..., {required: Fn}]}}
	//   2. one option per field carrying that field's own typed schema:
	//      {type: object, properties: {Fi: <fieldSchema>}, required: [Fi]}
	//
	// `oneOf` requires exactly one sub-schema to match, so:
	//   - zero set      → only the guard matches            → passes
	//   - exactly one Fi → only the Fi option matches        → passes
	//   - two or more   → multiple Fi options match         → fails
	//
	// Each per-field option embeds the field's full schema (a $ref for
	// nested message types, the inlined schema for scalars and WKTs),
	// not just `required`.
	//
	// The same property schemas also live on the parent's top-level
	// `properties` map, so consumers that don't walk into `oneOf` still
	// see the full set of fields. The duplication is intentional —
	// `properties`, `required`, and `oneOf` are orthogonal in JSON
	// Schema and tooling tends to consult them independently.
	//
	// Single-field oneof groups produce a trivially-true constraint
	// ("Fi is either present or not present"); we skip those for output
	// hygiene. proto3-optional fields use synthetic single-field oneofs
	// and are already filtered by splitOneofs.
	//
	// Multiple groups are independent constraints, encoded as an `allOf`
	// of one `oneOf` per group. A single non-trivial group is hoisted
	// directly onto the schema's `oneOf` for less verbose output.
	groupConstraints := make([]*SchemaOrRef, 0, len(oneofs))
	for _, g := range oneofs {
		// Collect only visible fields for the constraint.
		var visibleFields []*descriptor.Field
		for _, field := range g.fields {
			if isVisible(fieldVisibility(field), b.reg) {
				visibleFields = append(visibleFields, field)
			}
		}
		if len(visibleFields) < 2 {
			// Single-field (or empty) oneof groups are a no-op constraint, so skip them.
			continue
		}
		anyRequired := make([]*SchemaOrRef, 0, len(visibleFields))
		options := make([]*SchemaOrRef, 0, len(visibleFields)+1)
		for _, field := range visibleFields {
			anyRequired = append(anyRequired, &SchemaOrRef{Value: &Schema{
				Required: []string{jsonName(field)},
			}})
		}
		options = append(options, &SchemaOrRef{Value: &Schema{
			Type: SchemaType{"object"},
			Not:  &SchemaOrRef{Value: &Schema{AnyOf: anyRequired}},
		}})
		for _, field := range visibleFields {
			fname := jsonName(field)
			options = append(options, &SchemaOrRef{Value: &Schema{
				Type: SchemaType{"object"},
				Properties: map[string]*SchemaOrRef{
					fname: b.fieldSchema(field),
				},
				Required: []string{fname},
			}})
		}
		groupConstraints = append(groupConstraints, &SchemaOrRef{Value: &Schema{OneOf: options}})
	}

	switch len(groupConstraints) {
	case 0:
		// No oneof groups, nothing to do.
	case 1:
		// A single oneof group can be hoisted directly onto the schema for less verbose output.
		schema.OneOf = groupConstraints[0].Value.OneOf
	default:
		// Multiple groups are independent constraints, so combine them with allOf.
		schema.AllOf = groupConstraints
	}
}

// addProperty inserts a single field as a property of schema, attaching
// description (via $ref sibling for refs, or directly for inline schemas)
// and updating Required from field_behavior.
func (b *schemaBuilder) addProperty(schema *Schema, field *descriptor.Field) {
	if schema.Properties == nil {
		schema.Properties = make(map[string]*SchemaOrRef)
	}
	name := jsonName(field)
	prop := b.propertySchema(field)
	schema.Properties[name] = prop

	if hasFieldBehavior(field, annotations.FieldBehavior_REQUIRED) {
		schema.Required = append(schema.Required, name)
	}
}

// propertySchema produces a property schema for the given field, with
// description and field-behavior flags applied. Description goes on the
// $ref sibling for referenced types, or directly on inline schemas.
//
// A field-level openapiv3_field annotation overrides the comment-derived
// description and may attach a title. Title cannot sit as a $ref sibling,
// so for referenced fields its presence forces an allOf wrapper (same
// mechanism as deprecated/readOnly/writeOnly).
func (b *schemaBuilder) propertySchema(field *descriptor.Field) *SchemaOrRef {
	prop := b.fieldSchema(field)
	desc := fieldComments(b.reg, field)
	ann, hasAnn := fieldSchemaAnnotation(field)
	if hasAnn && ann.GetDescription() != "" {
		desc = ann.GetDescription()
	}
	if hasAnn {
		ann = checkedValidationAnnotation(field, ann)
	}

	if prop.Ref != "" {
		// 3.1.0 allows description as a sibling of $ref, but title and
		// deprecated must live on a real schema body — so an annotation
		// that sets either, like readOnly/writeOnly/deprecated cascade,
		// forces an allOf wrapper.
		if needsAllOfWrap(field) || annotationNeedsSchemaBody(ann) {
			wrapped := &Schema{AllOf: []*SchemaOrRef{{Ref: prop.Ref}}}
			if desc != "" {
				wrapped.Description = desc
			}
			applyFieldFlags(wrapped, field)
			applySchemaBodyOverride(wrapped, ann)
			if hasAnn {
				applyValueValidation(wrapped, ann)
			}
			return &SchemaOrRef{Value: wrapped}
		}
		if desc != "" {
			prop.Description = desc
		}
		return prop
	}

	if prop.Value != nil {
		if desc != "" {
			prop.Value.Description = desc
		}
		applyFieldFlags(prop.Value, field)
		applySchemaBodyOverride(prop.Value, ann)
		if hasAnn {
			applyFieldValidation(prop.Value, field, ann)
		}
	}
	return prop
}

// applyFieldValidation applies the validation keywords of a field-level
// annotation to an inline field schema. A singular field takes the value
// keywords itself. A repeated field takes the array keywords, and its items
// take the value keywords. A map field's values take the value keywords;
// array keywords don't apply to a map and are skipped.
func applyFieldValidation(s *Schema, field *descriptor.Field, ann *options.Schema) {
	if field.GetLabel() != descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		applyValueValidation(s, ann)
		return
	}
	if s.AdditionalProperties != nil {
		if hasArrayValidation(ann) {
			grpclog.Infof("protoc-gen-openapiv3: openapiv3_field on map field %q: min_items, max_items and unique_items don't apply to maps; skipping them", field.GetName())
		}
		s.AdditionalProperties.Schema = withValueValidation(s.AdditionalProperties.Schema, ann)
		return
	}
	applyArrayValidation(s, ann)
	s.Items = withValueValidation(s.Items, ann)
}

// validationFieldNames lists the validation keyword fields of the Schema
// annotation.
var validationFieldNames = []protoreflect.Name{
	"multiple_of", "maximum", "exclusive_maximum", "minimum", "exclusive_minimum",
	"max_length", "min_length", "pattern", "max_items", "min_items", "unique_items",
}

// checkedValidationAnnotation returns the field annotation, or a copy without
// its validation keywords when they can't be valid JSON Schema, e.g. a
// minimum above the maximum. The problem is logged and the rest of the
// annotation still applies.
func checkedValidationAnnotation(field *descriptor.Field, ann *options.Schema) *options.Schema {
	err := validateSchemaValidation(ann)
	if err == nil {
		return ann
	}
	grpclog.Infof("protoc-gen-openapiv3: openapiv3_field on field %q: %v; skipping its validation keywords", field.GetName(), err)
	return withoutSchemaFields(ann, validationFieldNames...)
}

// withoutSchemaFields returns a copy of a Schema annotation with the named
// fields cleared.
func withoutSchemaFields(ann *options.Schema, names ...protoreflect.Name) *options.Schema {
	clean := proto.Clone(ann).(*options.Schema)
	m := clean.ProtoReflect()
	fields := m.Descriptor().Fields()
	for _, name := range names {
		m.Clear(fields.ByName(name))
	}
	return clean
}

// needsAllOfWrap reports whether a referenced field needs an allOf wrapper to
// carry per-occurrence flags (read-only / write-only / deprecated). A pure
// description does not.
func needsAllOfWrap(field *descriptor.Field) bool {
	if fieldDeprecated(field) {
		return true
	}
	for _, fb := range fieldBehaviors(field) {
		switch fb {
		case annotations.FieldBehavior_OUTPUT_ONLY, annotations.FieldBehavior_INPUT_ONLY:
			return true
		}
	}
	return false
}

// applyFieldFlags writes per-field schema-level flags (deprecated, readOnly,
// writeOnly) onto an inline schema. Required is handled at the parent.
func applyFieldFlags(s *Schema, field *descriptor.Field) {
	if fieldDeprecated(field) {
		s.Deprecated = true
	}
	for _, fb := range fieldBehaviors(field) {
		switch fb {
		case annotations.FieldBehavior_OUTPUT_ONLY:
			s.ReadOnly = true
		case annotations.FieldBehavior_INPUT_ONLY:
			s.WriteOnly = true
		}
	}
}

// fieldDeprecated reports whether a field should be flagged deprecated in
// the emitted schema. The flag cascades from the enclosing message and
// file: a field is deprecated if the field itself, its containing message,
// or the proto file that declares it is marked with `deprecated = true`.
func fieldDeprecated(field *descriptor.Field) bool {
	return field.GetOptions().GetDeprecated() ||
		field.Message.GetOptions().GetDeprecated() ||
		field.Message.File.GetOptions().GetDeprecated()
}

// methodDeprecated reports whether an RPC method should be flagged
// deprecated. The flag cascades from the service and file: a method is
// deprecated if the method itself, its service, or the proto file is
// marked deprecated. OpenAPI 3.1 has no `deprecated` flag on tags, so
// cascading service-level deprecation into every method of the service
// is the only way to reflect it.
func methodDeprecated(m *descriptor.Method) bool {
	return m.GetOptions().GetDeprecated() ||
		m.Service.GetOptions().GetDeprecated() ||
		m.Service.File.GetOptions().GetDeprecated()
}

// messageDeprecated reports whether a message component schema should
// be flagged deprecated. The flag cascades from the file: a message is
// deprecated if the message itself or the proto file is marked
// deprecated. Nested types are left alone — they're separately-named
// component schemas and deprecate independently of any outer message.
func messageDeprecated(msg *descriptor.Message) bool {
	return msg.GetOptions().GetDeprecated() ||
		msg.File.GetOptions().GetDeprecated()
}

// enumDeprecated reports whether an enum component schema should be
// flagged deprecated. The flag cascades from the file.
func enumDeprecated(enum *descriptor.Enum) bool {
	return enum.GetOptions().GetDeprecated() ||
		enum.File.GetOptions().GetDeprecated()
}

// ensureEnumSchema generates a component schema for the given enum if it
// has not been emitted yet. Enum values are rendered as their string names.
//
// The grpc-gateway runtime (via protojson) actually accepts enum values on
// the wire as either string names or integer numbers, but encoding that
// dual acceptance in the schema breaks consumer tooling: openapi-generator-
// cli's Go target produces an unbuildable wrapper type for both the
// `oneOf`-of-homogeneous-enums form (pulls in gopkg.in/validator.v2 plus a
// painful discriminator wrapper) and the `type: [string, integer]`
// mixed-type form (literally writes `anyOf<string,integer>` as the Go type
// name — an unimplemented codegen branch). Until tooling catches up, we
// document the string form in the spec and rely on protojson's leniency
// to accept the integer form at the gateway boundary.
func (b *schemaBuilder) ensureEnumSchema(enum *descriptor.Enum) {
	name := schemaName(enum.FQEN())
	if _, exists := b.doc.Components.Schemas[name]; exists {
		return
	}
	values := make([]any, 0, len(enum.Value))
	for _, v := range enum.Value {
		if !isVisible(enumValueVisibility(v), b.reg) {
			// Enum value is hidden by visibility rules, skip.
			continue
		}
		values = append(values, v.GetName())
	}
	schema := &Schema{
		Type:       SchemaType{"string"},
		Deprecated: enumDeprecated(enum),
	}
	if len(values) == 0 {
		// Every value is hidden by visibility rules. We can't drop the
		// component schema — a visible field may still reference it — so
		// fall back to an unconstrained string and warn. The user almost
		// certainly wants to either broaden their selectors or hide the
		// referring fields as well.
		grpclog.Infof("protoc-gen-openapiv3: enum %q has no visible values under current visibility_restriction_selectors; emitting as unconstrained string", enum.FQEN())
	} else {
		schema.Enum = values
	}
	if desc := enumComments(b.reg, enum); desc != "" {
		schema.Description = desc
	}
	b.doc.Components.Schemas[name] = &SchemaOrRef{Value: schema}
}

// oneofGroup is a oneof declaration plus its constituent fields.
type oneofGroup struct {
	name   string
	fields []*descriptor.Field
}

// splitOneofs separates regular fields from real (non-synthetic) oneof groups
// in declaration order. proto3-optional fields use synthetic single-field
// oneofs which we treat as regular optional fields.
func splitOneofs(msg *descriptor.Message) (regular []*descriptor.Field, groups []oneofGroup) {
	byIndex := make(map[int32]*oneofGroup)
	for _, field := range msg.Fields {
		if field.OneofIndex != nil && !field.GetProto3Optional() {
			idx := field.GetOneofIndex()
			grp, ok := byIndex[idx]
			if !ok {
				grp = &oneofGroup{name: msg.GetOneofDecl()[idx].GetName()}
				byIndex[idx] = grp
			}
			grp.fields = append(grp.fields, field)
			continue
		}
		regular = append(regular, field)
	}
	for i := range msg.GetOneofDecl() {
		if grp, ok := byIndex[int32(i)]; ok {
			groups = append(groups, *grp)
		}
	}
	return regular, groups
}

// fieldBehaviors returns the [(google.api.field_behavior) = ...] entries on a
// field, or nil if there are none.
func fieldBehaviors(field *descriptor.Field) []annotations.FieldBehavior {
	if field.Options == nil {
		return nil
	}
	if !proto.HasExtension(field.Options, annotations.E_FieldBehavior) {
		return nil
	}
	out, _ := proto.GetExtension(field.Options, annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	return out
}

func hasFieldBehavior(field *descriptor.Field, target annotations.FieldBehavior) bool {
	return slices.Contains(fieldBehaviors(field), target)
}

// jsonName returns the JSON name we use for a proto field. We always honor
// the proto json_name option since the runtime uses
// JSON names by default and we'd rather match what the wire produces.
func jsonName(field *descriptor.Field) string {
	if name := field.GetJsonName(); name != "" {
		return name
	}
	return field.GetName()
}
