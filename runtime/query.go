package runtime

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	field_mask "google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// splitMapKey splits a query parameter name of the form "field[key]" into the part before the
// bracket and the key inside it, reporting whether the name has that shape at all.
//
// This replaces a FindStringSubmatch against `^(.*)\[(.*)\]$`, which ran for every query
// parameter and cost two allocations each -- the submatch slice and the backtracker's state --
// to answer a question that is two index operations. The returned strings are slices of the
// caller's key, so nothing is copied; the caller rebuilds "[key]" as key[len(prefix):] rather
// than concatenating it back together.
//
// The regexp is matched exactly, including two details worth spelling out:
//
//   - The first group is greedy, so the bracket that counts is the last one before the final
//     "]". "a[b]c]" splits into "a" and "b]c", which is what LastIndexByte over everything but
//     the final byte finds.
//   - Go's regexp does not let "." match a newline and anchors ^ and $ at the ends of the text,
//     so a key containing a newline could never match the pattern no matter where the brackets
//     sat. The explicit newline check keeps that, rather than quietly starting to treat
//     "a\n[b]" as a map key.
func splitMapKey(key string) (prefix, inner string, ok bool) {
	if len(key) < 2 || key[len(key)-1] != ']' || strings.IndexByte(key, '\n') >= 0 {
		return "", "", false
	}
	open := strings.LastIndexByte(key[:len(key)-1], '[')
	if open < 0 {
		return "", "", false
	}
	return key[:open], key[open+1 : len(key)-1], true
}

var currentQueryParser QueryParameterParser = &DefaultQueryParser{}

// QueryParameterParser defines interface for all query parameter parsers
type QueryParameterParser interface {
	Parse(msg proto.Message, values url.Values, filter *utilities.DoubleArray) error
}

// PopulateQueryParameters parses query parameters
// into "msg" using current query parser
func PopulateQueryParameters(msg proto.Message, values url.Values, filter *utilities.DoubleArray) error {
	return currentQueryParser.Parse(msg, values, filter)
}

// DefaultQueryParser is a QueryParameterParser which implements the default
// query parameters parsing behavior.
//
// See https://github.com/grpc-ecosystem/grpc-gateway/issues/2632 for more context.
type DefaultQueryParser struct{}

// Parse populates "values" into "msg".
// A value is ignored if its key starts with one of the elements in "filter",
// or names a field that contains one of them.
func (*DefaultQueryParser) Parse(msg proto.Message, values url.Values, filter *utilities.DoubleArray) error {
	// A field is addressable by both its proto name and its JSON name, so two
	// keys can set the same one. Record which fields have been set and refuse a
	// second key for a field, the way protojson refuses a duplicate field in a
	// body, instead of letting map iteration order pick the value that survives.
	seen := make(map[string]struct{}, len(values))
	var one [1]string
	for key, values := range values {
		fieldKey, mapKey := key, ""
		if prefix, inner, ok := splitMapKey(key); ok {
			fieldKey, mapKey = prefix, key[len(prefix):]
			values = append([]string{inner}, values...)
		}

		msgValue := msg.ProtoReflect()
		fieldPath := normalizeFieldPath(msgValue, splitFieldPath(fieldKey, &one))
		if filter.HasCommonPrefix(fieldPath) || containsFilteredField(filter, fieldPath) {
			continue
		}
		field := strings.Join(fieldPath, ".") + mapKey
		if _, ok := seen[field]; ok {
			return fmt.Errorf("duplicate field %q", field)
		}
		seen[field] = struct{}{}
		if err := populateFieldValueFromPath(msgValue, fieldPath, values, mapKey != ""); err != nil {
			return err
		}
	}
	return nil
}

// splitFieldPath splits key at each ".". A key without a "." is returned in
// one, which saves an allocation for the most common keys.
func splitFieldPath(key string, one *[1]string) []string {
	if strings.IndexByte(key, '.') < 0 {
		one[0] = key
		return one[:]
	}
	return strings.Split(key, ".")
}

// containsFilteredField reports whether fieldPath names a field that contains
// one of the sequences in filter, such as "id" for a path parameter bound to
// "id.value". Setting such a field from the query, which the parser can do for
// well-known types like wrappers and timestamps, would replace the whole
// message and with it the value already bound from the path or body.
func containsFilteredField(filter *utilities.DoubleArray, fieldPath []string) bool {
	if len(filter.Base) == 0 {
		return false
	}

	var i int
	for _, t := range fieldPath {
		code, ok := filter.Encoding[t]
		if !ok {
			return false
		}
		j := filter.Base[i] + code
		if len(filter.Check) <= j || filter.Check[j] != i+1 {
			return false
		}
		i = j
	}
	return true
}

// PopulateFieldFromPath sets a value in a nested Protobuf structure.
func PopulateFieldFromPath(msg proto.Message, fieldPathString string, value string) error {
	fieldPath := strings.Split(fieldPathString, ".")
	return populateFieldValueFromPath(msg.ProtoReflect(), fieldPath, []string{value}, false)
}

// PopulateRepeatedFieldFromPath sets a repeated field in a nested Protobuf structure.
// It replaces the values the field already has.
func PopulateRepeatedFieldFromPath(msg proto.Message, fieldPathString string, values []string) error {
	fieldPath := strings.Split(fieldPathString, ".")
	clearFieldFromPath(msg.ProtoReflect(), fieldPath)
	return populateFieldValueFromPath(msg.ProtoReflect(), fieldPath, values, false)
}

// clearFieldFromPath clears the field at fieldPath without creating its parent messages.
func clearFieldFromPath(msgValue protoreflect.Message, fieldPath []string) {
	for i, fieldName := range fieldPath {
		fields := msgValue.Descriptor().Fields()
		fieldDescriptor := fields.ByName(protoreflect.Name(fieldName))
		if fieldDescriptor == nil {
			fieldDescriptor = fields.ByJSONName(fieldName)
		}
		if fieldDescriptor == nil || !msgValue.Has(fieldDescriptor) {
			return
		}
		if i == len(fieldPath)-1 {
			msgValue.Clear(fieldDescriptor)
			return
		}
		if fieldDescriptor.Message() == nil || fieldDescriptor.Cardinality() == protoreflect.Repeated {
			return
		}
		msgValue = msgValue.Mutable(fieldDescriptor).Message()
	}
}

// normalizeFieldPath replaces the elements of fieldPath with the proto names of
// the fields they select. Elements after the first one that cannot be followed
// are kept as they are.
func normalizeFieldPath(msgValue protoreflect.Message, fieldPath []string) []string {
	// newFieldPath stays nil while every element is already a proto name, so
	// the common case returns fieldPath without a copy.
	var newFieldPath []string
	for i, fieldName := range fieldPath {
		fields := msgValue.Descriptor().Fields()
		// Like protojson, prefer the JSON name: it may be the proto name of another field.
		fieldDesc := fields.ByJSONName(fieldName)
		if fieldDesc == nil {
			fieldDesc = fields.ByTextName(fieldName)
		}
		if fieldDesc == nil {
			break
		}

		if name := string(fieldDesc.Name()); newFieldPath != nil {
			newFieldPath = append(newFieldPath, name)
		} else if name != fieldName {
			newFieldPath = make([]string, i, len(fieldPath))
			copy(newFieldPath, fieldPath)
			newFieldPath = append(newFieldPath, name)
		}

		// If this is the last element, we're done
		if i == len(fieldPath)-1 {
			break
		}

		// Only singular message fields are allowed
		if fieldDesc.Message() == nil || fieldDesc.Cardinality() == protoreflect.Repeated {
			break
		}

		// Get the nested message
		msgValue = msgValue.Get(fieldDesc).Message()
	}

	if newFieldPath == nil {
		return fieldPath
	}
	return append(newFieldPath, fieldPath[len(newFieldPath):]...)
}

func populateFieldValueFromPath(msgValue protoreflect.Message, fieldPath []string, values []string, hasMapKey bool) error {
	if len(fieldPath) < 1 {
		return errors.New("no field path")
	}
	if len(values) < 1 {
		return errors.New("no value provided")
	}

	var fieldDescriptor protoreflect.FieldDescriptor
	for i, fieldName := range fieldPath {
		fields := msgValue.Descriptor().Fields()

		// Get field by name
		fieldDescriptor = fields.ByName(protoreflect.Name(fieldName))
		if fieldDescriptor == nil {
			fieldDescriptor = fields.ByJSONName(fieldName)
			if fieldDescriptor == nil {
				// We're not returning an error here because this could just be
				// an extra query parameter that isn't part of the request.
				grpclog.Infof("field not found in %q: %q", msgValue.Descriptor().FullName(), strings.Join(fieldPath, "."))
				return nil
			}
		}

		// Check if oneof already set
		if of := fieldDescriptor.ContainingOneof(); of != nil && !of.IsSynthetic() {
			if f := msgValue.WhichOneof(of); f != nil {
				if fieldDescriptor.Message() == nil || fieldDescriptor.FullName() != f.FullName() {
					return fmt.Errorf("field already set for oneof %q", of.FullName().Name())
				}
			}
		}

		// If this is the last element, we're done
		if i == len(fieldPath)-1 {
			break
		}

		// Only singular message fields are allowed
		if fieldDescriptor.Message() == nil || fieldDescriptor.Cardinality() == protoreflect.Repeated {
			return fmt.Errorf("invalid path: %q is not a message", fieldName)
		}

		if i >= protowire.DefaultRecursionLimit {
			return fmt.Errorf("invalid path: nested deeper than %d messages", protowire.DefaultRecursionLimit)
		}

		// Get the nested message
		msgValue = msgValue.Mutable(fieldDescriptor).Message()
	}

	// A key using the map syntax (field[key]=value) must name a map field,
	// or a repeated field of key/value messages laid out like map entries.
	// Otherwise the bracket content would be bound as if it were a regular
	// value: appended as a phantom element of a repeated field, or counted
	// as a second value for a singular one.
	if hasMapKey && !fieldDescriptor.IsMap() {
		if isKeyValueList(fieldDescriptor) {
			return populateKeyValueListField(fieldDescriptor, msgValue.Mutable(fieldDescriptor).List(), values)
		}
		return fmt.Errorf("field %q is not a map", fieldDescriptor.FullName().Name())
	}

	switch {
	case fieldDescriptor.IsList():
		return populateRepeatedField(fieldDescriptor, msgValue.Mutable(fieldDescriptor).List(), values)
	case fieldDescriptor.IsMap():
		return populateMapField(fieldDescriptor, msgValue.Mutable(fieldDescriptor).Map(), values)
	}

	if len(values) > 1 {
		return fmt.Errorf("too many values for field %q: %s", fieldDescriptor.FullName().Name(), strings.Join(values, ", "))
	}

	return populateField(fieldDescriptor, msgValue, values[0])
}

func populateField(fieldDescriptor protoreflect.FieldDescriptor, msgValue protoreflect.Message, value string) error {
	v, err := parseField(fieldDescriptor, value)
	if err != nil {
		return fmt.Errorf("parsing field %q: %w", fieldDescriptor.FullName().Name(), err)
	}

	msgValue.Set(fieldDescriptor, v)
	return nil
}

func populateRepeatedField(fieldDescriptor protoreflect.FieldDescriptor, list protoreflect.List, values []string) error {
	for _, value := range values {
		v, err := parseField(fieldDescriptor, value)
		if err != nil {
			return fmt.Errorf("parsing list %q: %w", fieldDescriptor.FullName().Name(), err)
		}
		list.Append(v)
	}

	return nil
}

func populateMapField(fieldDescriptor protoreflect.FieldDescriptor, mp protoreflect.Map, values []string) error {
	if len(values) != 2 {
		return fmt.Errorf("more than one value provided for key %q in map %q", values[0], fieldDescriptor.FullName())
	}

	key, err := parseMapKey(fieldDescriptor.MapKey(), values[0])
	if err != nil {
		return fmt.Errorf("parsing map key %q: %w", fieldDescriptor.FullName().Name(), err)
	}
	// Parse refuses a field named twice, but one map entry can be named by
	// several keys: "m[k]=v" and "m=k&m=v", or "m[1]" and "m[01]" for an
	// integer key. Refuse the second, as protojson does for a body, rather
	// than letting the order Parse visits the keys in pick the value.
	if mp.Has(key.MapKey()) {
		return fmt.Errorf("duplicate key %q in map %q", key.MapKey().String(), fieldDescriptor.FullName())
	}

	value, err := parseField(fieldDescriptor.MapValue(), values[1])
	if err != nil {
		return fmt.Errorf("parsing map value %q: %w", fieldDescriptor.FullName().Name(), err)
	}

	mp.Set(key.MapKey(), value)

	return nil
}

// isKeyValueList reports whether fieldDescriptor is a repeated message field
// whose message has exactly a singular "key" and a singular "value" field.
// Such a field is shaped like a map entry list, but can hold more than one
// value for a key.
func isKeyValueList(fieldDescriptor protoreflect.FieldDescriptor) bool {
	if !fieldDescriptor.IsList() || fieldDescriptor.Message() == nil {
		return false
	}
	fields := fieldDescriptor.Message().Fields()
	if fields.Len() != 2 {
		return false
	}
	key, value := fields.ByName("key"), fields.ByName("value")
	return key != nil && key.Cardinality() != protoreflect.Repeated &&
		value != nil && value.Cardinality() != protoreflect.Repeated
}

// populateKeyValueListField appends one key/value message to list for each of
// values[1:], all with the key values[0].
func populateKeyValueListField(fieldDescriptor protoreflect.FieldDescriptor, list protoreflect.List, values []string) error {
	fields := fieldDescriptor.Message().Fields()
	keyField, valueField := fields.ByName("key"), fields.ByName("value")

	key, err := parseField(keyField, values[0])
	if err != nil {
		return fmt.Errorf("parsing map key %q: %w", fieldDescriptor.FullName().Name(), err)
	}

	for _, value := range values[1:] {
		v, err := parseField(valueField, value)
		if err != nil {
			return fmt.Errorf("parsing map value %q: %w", fieldDescriptor.FullName().Name(), err)
		}
		entry := list.NewElement()
		entry.Message().Set(keyField, key)
		entry.Message().Set(valueField, v)
		list.Append(entry)
	}

	return nil
}

// parseMapKey parses a map key the way the proto3 JSON mapping does.
//
// An integer map key is not a JSON number: it is a JSON object member name, and
// protojson reads it with strconv.ParseInt or strconv.ParseUint directly rather
// than through the number grammar (see unmarshalMapKey in
// google.golang.org/protobuf/encoding/protojson). So where an integer *value*
// may be spelled "1e2" or "5.0" but not "+1" or "010", an integer *key* is the
// other way round. Keep a key named in a query parameter in step with the same
// key in a request body by parsing it the same way.
//
// Only integer keys differ; every other kind of key parses as an ordinary
// field.
func parseMapKey(fieldDescriptor protoreflect.FieldDescriptor, value string) (protoreflect.Value, error) {
	switch fieldDescriptor.Kind() {
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfInt32(int32(v)), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfInt64(v), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfUint32(uint32(v)), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfUint64(v), nil
	default:
		return parseField(fieldDescriptor, value)
	}
}

func parseField(fieldDescriptor protoreflect.FieldDescriptor, value string) (protoreflect.Value, error) {
	switch fieldDescriptor.Kind() {
	case protoreflect.BoolKind:
		v, err := strconv.ParseBool(value)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfBool(v), nil
	case protoreflect.EnumKind:
		enum, err := protoregistry.GlobalTypes.FindEnumByName(fieldDescriptor.Enum().FullName())
		if err != nil {
			if errors.Is(err, protoregistry.NotFound) {
				return protoreflect.Value{}, fmt.Errorf("enum %q is not registered", fieldDescriptor.Enum().FullName())
			}
			return protoreflect.Value{}, fmt.Errorf("failed to look up enum: %w", err)
		}
		// Look for enum by name
		v := enum.Descriptor().Values().ByName(protoreflect.Name(value))
		if v == nil {
			i, err := parseInt(value, 32)
			if err != nil {
				return protoreflect.Value{}, fmt.Errorf("%q is not a valid value", value)
			}
			// Look for enum by number
			if v = enum.Descriptor().Values().ByNumber(protoreflect.EnumNumber(i)); v == nil {
				// A proto3 enum is open: numeric values unknown to this
				// descriptor are still valid and must be preserved, the way
				// protojson accepts them. Closed (proto2) enums reject them.
				if !fieldDescriptor.Enum().IsClosed() {
					return protoreflect.ValueOfEnum(protoreflect.EnumNumber(i)), nil
				}
				return protoreflect.Value{}, fmt.Errorf("%q is not a valid value", value)
			}
		}
		return protoreflect.ValueOfEnum(v.Number()), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		v, err := parseInt(value, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfInt32(int32(v)), nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		v, err := parseInt(value, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfInt64(v), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		v, err := parseUint(value, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfUint32(uint32(v)), nil
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		v, err := parseUint(value, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfUint64(v), nil
	case protoreflect.FloatKind:
		v, err := parseFloat(value, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfFloat32(float32(v)), nil
	case protoreflect.DoubleKind:
		v, err := parseFloat(value, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfFloat64(v), nil
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(value), nil
	case protoreflect.BytesKind:
		v, err := Bytes(value)
		if err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfBytes(v), nil
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return parseMessage(fieldDescriptor.Message(), value)
	default:
		panic(fmt.Sprintf("unknown field kind: %v", fieldDescriptor.Kind()))
	}
}

// fieldMaskPathToSnakeCase converts a single google.protobuf.FieldMask path
// from the camelCase form used in JSON to the snake_case form in which
// FieldMask paths are stored, mirroring how protojson decodes a FieldMask
// (see strs.JSONSnakeCase in google.golang.org/protobuf). Query parameters
// are not protojson input, so paths that are already in snake_case are
// returned unchanged.
func fieldMaskPathToSnakeCase(path string) string {
	if !strings.ContainsAny(path, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return path
	}
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); i++ {
		c := path[i]
		if 'A' <= c && c <= 'Z' {
			b.WriteByte('_')
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// isJSONDuration reports whether value is a google.protobuf.Duration written in
// the protobuf JSON form: a decimal number of seconds followed by "s", as in
// "1s", "1.5s" or "315576000000s". The unit suffixes time.ParseDuration takes
// are not that form, since a letter sits between the number and the "s" of
// "1ns", "100ms" and "1us", and "1h" and "1m" do not end in "s" at all.
//
// Whether the number itself is one protojson accepts is left to protojson.
func isJSONDuration(value string) bool {
	seconds, ok := strings.CutSuffix(value, "s")
	if !ok {
		return false
	}
	seconds = strings.TrimPrefix(strings.TrimPrefix(seconds, "-"), "+")

	var digits, points int
	for i := range len(seconds) {
		switch c := seconds[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == '.':
			points++
		default:
			return false
		}
	}

	return digits > 0 && points <= 1
}

func parseMessage(msgDescriptor protoreflect.MessageDescriptor, value string) (protoreflect.Value, error) {
	var msg proto.Message
	switch msgDescriptor.FullName() {
	case "google.protobuf.Timestamp":
		// Read by protojson, which encodes the responses, so a query parameter
		// is read exactly as the same value in a body or a path parameter is.
		// time.RFC3339Nano would instead drop the tenth and later digits of a
		// fraction of a second, which protojson refuses.
		var ts timestamppb.Timestamp
		if err := protojson.Unmarshal([]byte(strconv.Quote(value)), &ts); err != nil {
			return protoreflect.Value{}, err
		}
		msg = &ts
	case "google.protobuf.Duration":
		// A value in the protobuf JSON form, a decimal number of seconds
		// followed by "s", is read by protojson for the same reason, and
		// because time.ParseDuration drops any part of it finer than a
		// nanosecond: "0.0000000001s" would arrive as a zero duration.
		// protojson also covers the whole +-10000 year range of a Duration,
		// which time.Duration, about +-292 years, does not.
		if isJSONDuration(value) {
			var pd durationpb.Duration
			if err := protojson.Unmarshal([]byte(strconv.Quote(value)), &pd); err != nil {
				return protoreflect.Value{}, err
			}
			msg = &pd
			break
		}
		// Anything else is read as a Go duration string, so that the unit
		// suffixes time.ParseDuration understands, such as "1h" and "100ms",
		// keep working.
		d, err := time.ParseDuration(value)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = durationpb.New(d)
	case "google.protobuf.DoubleValue":
		v, err := parseFloat(value, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.Double(v)
	case "google.protobuf.FloatValue":
		v, err := parseFloat(value, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.Float(float32(v))
	case "google.protobuf.Int64Value":
		v, err := parseInt(value, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.Int64(v)
	case "google.protobuf.Int32Value":
		v, err := parseInt(value, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.Int32(int32(v))
	case "google.protobuf.UInt64Value":
		v, err := parseUint(value, 64)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.UInt64(v)
	case "google.protobuf.UInt32Value":
		v, err := parseUint(value, 32)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.UInt32(uint32(v))
	case "google.protobuf.BoolValue":
		v, err := strconv.ParseBool(value)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.Bool(v)
	case "google.protobuf.StringValue":
		msg = wrapperspb.String(value)
	case "google.protobuf.BytesValue":
		v, err := Bytes(value)
		if err != nil {
			return protoreflect.Value{}, err
		}
		msg = wrapperspb.Bytes(v)
	case "google.protobuf.FieldMask":
		fm := &field_mask.FieldMask{}
		// protojson trims the value before deciding that it holds no path, so
		// trim it here too, rather than reading a blank one as a single empty
		// path.
		if paths := strings.TrimSpace(value); paths != "" {
			for _, path := range strings.Split(paths, ",") {
				snake := fieldMaskPathToSnakeCase(path)
				// Unlike protojson, a path already written in snake_case is
				// accepted, so that both spellings of a field work here. It
				// still has to be a field path, though: an empty one, as in
				// "a,,b", or one carrying a space or punctuation would
				// otherwise reach the backend, which cannot act on it, in a
				// mask the same request would be refused for in its body.
				// The one exception is "*", which AIP-134 defines as a full replacement.
				if snake != "*" && !protoreflect.FullName(snake).IsValid() {
					return protoreflect.Value{}, fmt.Errorf("google.protobuf.FieldMask.paths contains invalid path: %q", path)
				}
				fm.Paths = append(fm.Paths, snake)
			}
		}
		msg = fm
	case "google.protobuf.Value":
		var v structpb.Value
		if err := protojson.Unmarshal([]byte(value), &v); err != nil {
			return protoreflect.Value{}, err
		}
		msg = &v
	case "google.protobuf.Struct":
		var v structpb.Struct
		if err := protojson.Unmarshal([]byte(value), &v); err != nil {
			return protoreflect.Value{}, err
		}
		msg = &v
	case "google.protobuf.Empty":
		// An Empty carries nothing, so the only thing the value can say is that the
		// field is present. Accept the two spellings of "no content" and reject
		// anything else, rather than silently ignoring it.
		if value != "" && value != "{}" {
			return protoreflect.Value{}, fmt.Errorf("expected an empty value or %q, got %q", "{}", value)
		}
		msg = &emptypb.Empty{}
	default:
		return protoreflect.Value{}, fmt.Errorf("unsupported message type: %q", string(msgDescriptor.FullName()))
	}

	return protoreflect.ValueOfMessage(msg.ProtoReflect()), nil
}
