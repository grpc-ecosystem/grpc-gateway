package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// JSONPb is a Marshaler which marshals/unmarshals into/from JSON
// with the "google.golang.org/protobuf/encoding/protojson" marshaler.
// It supports the full functionality of protobuf unlike JSONBuiltin.
//
// The NewDecoder method returns a DecoderWrapper, so the underlying
// *json.Decoder methods can be used.
type JSONPb struct {
	protojson.MarshalOptions
	protojson.UnmarshalOptions
}

// ContentType always returns "application/json".
func (*JSONPb) ContentType(_ interface{}) string {
	return "application/json"
}

// Marshal marshals "v" into JSON.
func (j *JSONPb) Marshal(v interface{}) ([]byte, error) {
	if p, ok := v.(proto.Message); ok {
		// protojson already returns a freshly allocated slice that the caller owns, so
		// routing it through a bytes.Buffer only added an allocation and a copy of the
		// whole message per call. Every unary response goes through here.
		//
		// The error is returned with a nil slice rather than whatever protojson produced
		// alongside it, matching what the bytes.Buffer path did: marshalTo returned before
		// writing anything, so a failed Marshal never handed back partial output.
		b, err := j.MarshalOptions.Marshal(p)
		if err != nil {
			return nil, err
		}
		return b, nil
	}

	var buf bytes.Buffer
	if err := j.marshalTo(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (j *JSONPb) marshalTo(w io.Writer, v interface{}) error {
	p, ok := v.(proto.Message)
	if !ok {
		buf, err := j.marshalNonProtoField(v)
		if err != nil {
			return err
		}
		if j.Indent != "" && len(buf) > 0 {
			b := &bytes.Buffer{}
			if err := json.Indent(b, buf, "", j.Indent); err != nil {
				return err
			}
			buf = b.Bytes()
		}
		_, err = w.Write(buf)
		return err
	}

	b, err := j.MarshalOptions.Marshal(p)
	if err != nil {
		return err
	}

	_, err = w.Write(b)
	return err
}

var (
	// protoMessageType is stored to prevent constant lookup of the same type at runtime.
	protoMessageType = reflect.TypeFor[proto.Message]()
	nullValueType    = reflect.TypeFor[structpb.NullValue]()
)

// marshalNonProto marshals a non-message field of a protobuf message.
// This function does not correctly marshal arbitrary data structures into JSON,
// it is only capable of marshaling non-message field values of protobuf,
// i.e. primitive types, enums; pointers to primitives or enums; maps from
// integer/string types to primitives/enums/pointers to messages.
func (j *JSONPb) marshalNonProtoField(v interface{}) ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return []byte("null"), nil
		}
		rv = rv.Elem()
	}

	// encoding/json silently replaces invalid UTF-8 with U+FFFD. Reject it
	// as protojson does when marshaling the enclosing message.
	if rv.Kind() == reflect.String && !utf8.ValidString(rv.String()) {
		return nil, errors.New("invalid UTF-8 in string field")
	}

	if rv.Kind() == reflect.Slice {
		if rv.IsNil() {
			// A bytes field is not a list, so neither "[]" nor "null" fits:
			// write nothing for an unpopulated one.
			if rv.Type().Elem().Kind() == reflect.Uint8 {
				return nil, nil
			}
			if j.EmitUnpopulated || j.EmitDefaultValues {
				return []byte("[]"), nil
			}
			return []byte("null"), nil
		}

		if list, ok := rv.Interface().([]string); ok {
			for _, str := range list {
				if !utf8.ValidString(str) {
					return nil, errors.New("invalid UTF-8 in repeated string field")
				}
			}
		}

		// Unlike an unset response_body, a bytes element is present even
		// when nil. ProtoJSON encodes it as an empty base64 string.
		if list, ok := rv.Interface().([][]byte); ok {
			var normalized [][]byte
			for i, b := range list {
				if b == nil {
					if normalized == nil {
						normalized = slices.Clone(list)
					}
					normalized[i] = []byte{}
				}
			}
			if normalized != nil {
				return json.Marshal(normalized)
			}
		}

		if rv.Type().Elem().Implements(protoMessageType) {
			var buf bytes.Buffer
			if err := buf.WriteByte('['); err != nil {
				return nil, err
			}
			for i := 0; i < rv.Len(); i++ {
				if i != 0 {
					if err := buf.WriteByte(','); err != nil {
						return nil, err
					}
				}
				if err := j.marshalTo(&buf, rv.Index(i).Interface().(proto.Message)); err != nil {
					return nil, err
				}
			}
			if err := buf.WriteByte(']'); err != nil {
				return nil, err
			}

			return buf.Bytes(), nil
		}

		if rv.Type().Elem().Implements(typeProtoEnum) {
			isNullValue := rv.Type().Elem() == nullValueType
			var buf bytes.Buffer
			if err := buf.WriteByte('['); err != nil {
				return nil, err
			}
			for i := 0; i < rv.Len(); i++ {
				if i != 0 {
					if err := buf.WriteByte(','); err != nil {
						return nil, err
					}
				}
				if isNullValue {
					buf.WriteString("null")
					continue
				}
				var err error
				if name, ok := enumName(rv.Index(i)); ok && !j.UseEnumNumbers {
					_, err = buf.WriteString("\"" + name + "\"")
				} else {
					_, err = buf.WriteString(strconv.FormatInt(rv.Index(i).Int(), 10))
				}
				if err != nil {
					return nil, err
				}
			}
			if err := buf.WriteByte(']'); err != nil {
				return nil, err
			}

			return buf.Bytes(), nil
		}

		if k := rv.Type().Elem().Kind(); k == reflect.Float32 || k == reflect.Float64 {
			var buf bytes.Buffer
			buf.WriteByte('[')
			for i := 0; i < rv.Len(); i++ {
				if i != 0 {
					buf.WriteByte(',')
				}
				b, err := j.marshalNonProtoField(rv.Index(i).Interface())
				if err != nil {
					return nil, err
				}
				buf.Write(b)
			}
			buf.WriteByte(']')

			return buf.Bytes(), nil
		}
	}

	if rv.Kind() == reflect.Map {
		m := make(map[string]*json.RawMessage)
		// Stream chunks use map[string]any, where a nil response_body
		// must keep its standalone semantics.
		bytesMap := rv.Type().Elem() == reflect.TypeFor[[]byte]()
		for _, k := range rv.MapKeys() {
			// Replacing invalid bytes can turn distinct keys into duplicates.
			if k.Kind() == reflect.String && !utf8.ValidString(k.String()) {
				return nil, errors.New("invalid UTF-8 in map key")
			}
			value := rv.MapIndex(k)
			if bytesMap && value.IsNil() {
				value = reflect.ValueOf([]byte{})
			}
			buf, err := j.Marshal(value.Interface())
			if err != nil {
				return nil, err
			}
			m[fmt.Sprintf("%v", k.Interface())] = (*json.RawMessage)(&buf)
		}
		return json.Marshal(m)
	}
	// NullValue is always JSON null, even with UseEnumNumbers.
	if rv.Type() == nullValueType {
		return []byte("null"), nil
	}
	if _, ok := rv.Interface().(protoEnum); ok && !j.UseEnumNumbers {
		if name, ok := enumName(rv); ok {
			return json.Marshal(name)
		}
	}
	if k := rv.Kind(); k == reflect.Float32 || k == reflect.Float64 {
		// encoding/json refuses NaN and infinities, which protojson writes
		// as these strings.
		switch f := rv.Float(); {
		case math.IsNaN(f):
			return []byte(`"NaN"`), nil
		case math.IsInf(f, 1):
			return []byte(`"Infinity"`), nil
		case math.IsInf(f, -1):
			return []byte(`"-Infinity"`), nil
		}
	}
	return json.Marshal(rv.Interface())
}

// Unmarshal unmarshals JSON "data" into "v"
func (j *JSONPb) Unmarshal(data []byte, v interface{}) error {
	return ignoreDiscardedEnum(unmarshalJSONPb(data, j.UnmarshalOptions, v))
}

// NewDecoder returns a Decoder which reads JSON stream from "r".
func (j *JSONPb) NewDecoder(r io.Reader) Decoder {
	d := json.NewDecoder(r)
	return DecoderWrapper{
		Decoder:          d,
		UnmarshalOptions: j.UnmarshalOptions,
	}
}

// DecoderWrapper is a wrapper around a *json.Decoder that adds
// support for protos to the Decode method.
type DecoderWrapper struct {
	*json.Decoder
	protojson.UnmarshalOptions
}

// Decode wraps the embedded decoder's Decode method to support
// protos using a jsonpb.Unmarshaler.
func (d DecoderWrapper) Decode(v interface{}) error {
	return ignoreDiscardedEnum(decodeJSONPb(d.Decoder, d.UnmarshalOptions, v))
}

// NewEncoder returns an Encoder which writes JSON stream into "w".
func (j *JSONPb) NewEncoder(w io.Writer) Encoder {
	return EncoderFunc(func(v interface{}) error {
		if err := j.marshalTo(w, v); err != nil {
			return err
		}
		// mimic json.Encoder by adding a newline (makes output
		// easier to read when it contains multiple encoded items)
		_, err := w.Write(j.Delimiter())
		return err
	})
}

func unmarshalJSONPb(data []byte, unmarshaler protojson.UnmarshalOptions, v interface{}) error {
	d := json.NewDecoder(bytes.NewReader(data))
	err := decodeJSONPb(d, unmarshaler, v)
	if err != nil && err != errDiscardedEnum {
		return err
	}
	// Unmarshal is handed one whole message, so bytes after the first JSON
	// value are a malformed body, not the next message of a stream: protojson
	// and encoding/json both refuse them, and accepting them here discards
	// part of the request without saying so. NewDecoder is left alone, since
	// a client-streaming handler reads one value per call from it by design.
	if tok, err := d.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected data after the JSON value: %v", tok)
	}
	return err
}

func decodeJSONPb(d *json.Decoder, unmarshaler protojson.UnmarshalOptions, v interface{}) error {
	p, ok := v.(proto.Message)
	if !ok {
		return decodeNonProtoField(d, unmarshaler, v)
	}

	// Decode into bytes for marshalling
	var b json.RawMessage
	if err := d.Decode(&b); err != nil {
		return err
	}

	return unmarshaler.Unmarshal([]byte(b), p)
}

// An unknown enum name with DiscardUnknown leaves a standalone field
// unchanged. Collections need to skip the entry rather than insert a zero.
var errDiscardedEnum = errors.New("discarded unknown enum name")

func ignoreDiscardedEnum(err error) error {
	if err == errDiscardedEnum {
		return nil
	}
	return err
}

func decodeNonProtoField(d *json.Decoder, unmarshaler protojson.UnmarshalOptions, v interface{}) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Ptr {
		return fmt.Errorf("%T is not a pointer", v)
	}
	var firstNil reflect.Value
	for rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			if !firstNil.IsValid() {
				firstNil = rv
			}
			rv.Set(reflect.New(rv.Type().Elem()))
		}
		if rv.Type().ConvertibleTo(typeProtoMessage) {
			// Decode into bytes for marshalling
			var b json.RawMessage
			if err := d.Decode(&b); err != nil {
				return err
			}

			return unmarshaler.Unmarshal([]byte(b), rv.Interface().(proto.Message))
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Map {
		if rv.IsNil() {
			rv.Set(reflect.MakeMap(rv.Type()))
		}
		conv, ok := convFromType[rv.Type().Key().Kind()]
		if !ok {
			return fmt.Errorf("unsupported type of map field key: %v", rv.Type().Key())
		}

		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		m := make(map[string]*json.RawMessage)
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		// encoding/json keeps the last value of a repeated key, while protojson
		// rejects a duplicate map key, also when two spellings convert to the
		// same key (e.g. "1" and "01"). Reject both here too.
		if err := checkObjectKeys(raw, unmarshaler); err != nil {
			return err
		}
		seen := make(map[any]struct{}, len(m))
		for k, v := range m {
			result := conv.Call([]reflect.Value{reflect.ValueOf(k)})
			if err := result[1].Interface(); err != nil {
				return err.(error)
			}
			bk := result[0]
			if _, ok := seen[bk.Interface()]; ok {
				return fmt.Errorf("duplicate map key %q", k)
			}
			seen[bk.Interface()] = struct{}{}
			bv := reflect.New(rv.Type().Elem())
			if v == nil {
				if err := rejectNullItem(rv.Type().Elem()); err != nil {
					return err
				}
				null := json.RawMessage("null")
				v = &null
			}
			err := unmarshalJSONPb(*v, unmarshaler, bv.Interface())
			if err == errDiscardedEnum {
				continue
			}
			if err != nil {
				return err
			}
			rv.SetMapIndex(bk, bv.Elem())
		}
		return nil
	}
	if rv.Kind() == reflect.Slice {
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return decodeScalarField(d, unmarshaler, &wrapperspb.BytesValue{}, v, rv)
		}

		var sl []json.RawMessage
		if err := d.Decode(&sl); err != nil {
			return err
		}
		if sl != nil {
			rv.Set(reflect.MakeSlice(rv.Type(), 0, 0))
		}
		for _, item := range sl {
			if string(item) == "null" {
				if err := rejectNullItem(rv.Type().Elem()); err != nil {
					return err
				}
			}
			bv := reflect.New(rv.Type().Elem())
			err := unmarshalJSONPb(item, unmarshaler, bv.Interface())
			if err == errDiscardedEnum {
				continue
			}
			if err != nil {
				return err
			}
			rv.Set(reflect.Append(rv, bv.Elem()))
		}
		return nil
	}
	if _, ok := rv.Interface().(protoEnum); ok {
		err := decodeEnumField(d, unmarshaler, v, rv)
		if err != nil && firstNil.IsValid() {
			firstNil.SetZero()
		}
		return err
	}
	if w := scalarWrapper(rv.Kind()); w != nil {
		return decodeScalarField(d, unmarshaler, w, v, rv)
	}
	return d.Decode(v)
}

func decodeEnumField(d *json.Decoder, unmarshaler protojson.UnmarshalOptions, v interface{}, rv reflect.Value) error {
	var repr interface{}
	if err := d.Decode(&repr); err != nil {
		return err
	}
	switch reprVal := repr.(type) {
	case string:
		// protojson writes enums by name, so accept the name here too.
		if e, ok := rv.Interface().(protoreflect.Enum); ok {
			if ev := e.Descriptor().Values().ByName(protoreflect.Name(reprVal)); ev != nil {
				rv.SetInt(int64(ev.Number()))
				return nil
			}
			if unmarshaler.DiscardUnknown {
				return errDiscardedEnum
			}
			return fmt.Errorf("invalid value %q for enum %s", reprVal, e.Descriptor().FullName())
		}
		return fmt.Errorf("unmarshaling of symbolic enum %q not supported: %T", repr, rv.Interface())
	case float64:
		// Enum values are int32 on the wire. A fractional or out-of-range
		// number would otherwise be silently truncated/wrapped into a bogus
		// enum here, unlike protojson which rejects it, so reject it too.
		if reprVal != math.Trunc(reprVal) || reprVal < math.MinInt32 || reprVal > math.MaxInt32 {
			return fmt.Errorf("%v is not a valid value for enum %T", repr, rv.Interface())
		}
		rv.Set(reflect.ValueOf(int32(reprVal)).Convert(rv.Type()))
		return nil
	case nil:
		// google.protobuf.NullValue is represented by JSON null, so keep it set.
		// For every other enum, protojson leaves a null field unset.
		if isNullValueEnum(rv.Type()) {
			rv.SetInt(0)
			return nil
		}
		if ptr := reflect.ValueOf(v).Elem(); ptr.Kind() == reflect.Ptr {
			ptr.SetZero()
		}
		return nil
	default:
		return fmt.Errorf("cannot assign %#v into Go type %T", repr, rv.Interface())
	}
}

func isNullValueEnum(t reflect.Type) bool {
	e, ok := reflect.Zero(t).Interface().(protoreflect.Enum)
	return ok && e.Descriptor().FullName() == "google.protobuf.NullValue"
}

// scalarWrapper returns an empty wrapper message whose JSON form is the bare
// value of a numeric or string field of kind k, or nil if k is neither.
func scalarWrapper(k reflect.Kind) proto.Message {
	switch k {
	case reflect.String:
		return &wrapperspb.StringValue{}
	case reflect.Int32:
		return &wrapperspb.Int32Value{}
	case reflect.Int64:
		return &wrapperspb.Int64Value{}
	case reflect.Uint32:
		return &wrapperspb.UInt32Value{}
	case reflect.Uint64:
		return &wrapperspb.UInt64Value{}
	case reflect.Float32:
		return &wrapperspb.FloatValue{}
	case reflect.Float64:
		return &wrapperspb.DoubleValue{}
	}
	return nil
}

// decodeScalarField decodes a numeric, string or bytes value into rv, the value
// v points to, the way protojson decodes the same field in a message.
// encoding/json rejects some of what protojson accepts and writes: 64-bit
// integers as quoted strings, numbers in quotes, "NaN" and "Infinity", and
// URL-safe base64. It also accepts strings protojson rejects, replacing
// invalid UTF-8 and unpaired surrogate escapes with U+FFFD.
func decodeScalarField(d *json.Decoder, unmarshaler protojson.UnmarshalOptions, w proto.Message, v interface{}, rv reflect.Value) error {
	var b json.RawMessage
	if err := d.Decode(&b); err != nil {
		return err
	}
	if string(b) == "null" {
		// Leave null to encoding/json, which clears an optional field.
		return json.Unmarshal(b, v)
	}
	if err := unmarshaler.Unmarshal(b, w); err != nil {
		return err
	}
	m := w.ProtoReflect()
	val := m.Get(m.Descriptor().Fields().ByName("value")).Interface()
	if bs, ok := val.([]byte); ok {
		rv.SetBytes(append([]byte{}, bs...))
		return nil
	}
	rv.Set(reflect.ValueOf(val).Convert(rv.Type()))
	return nil
}

// protojson leaves a null field unset, but rejects null scalar items in
// lists and maps. Let protojson handle messages such as google.protobuf.Value.
func rejectNullItem(t reflect.Type) error {
	if e, ok := reflect.Zero(t).Interface().(protoreflect.Enum); ok {
		if e.Descriptor().FullName() == "google.protobuf.NullValue" {
			return nil
		}
		return fmt.Errorf("invalid value null for enum %s", e.Descriptor().FullName())
	}
	if t.Kind() == reflect.Bool || t == reflect.TypeFor[[]byte]() || scalarWrapper(t.Kind()) != nil {
		return fmt.Errorf("invalid value null for %s", t)
	}
	return nil
}

// checkObjectKeys returns an error for the first key of the JSON object in
// data that appears more than once, or that protojson rejects as a string.
// encoding/json replaces invalid UTF-8 and unpaired surrogate escapes in a key
// with U+FFFD, so each key is checked in its raw form.
func checkObjectKeys(data []byte, unmarshaler protojson.UnmarshalOptions) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	seen := make(map[string]struct{})
	for d.More() {
		start := d.InputOffset()
		t, err := d.Token()
		if err != nil {
			return nil
		}
		rawKey := bytes.TrimLeft(data[start:d.InputOffset()], ", \t\r\n")
		if err := unmarshaler.Unmarshal(rawKey, &wrapperspb.StringValue{}); err != nil {
			return fmt.Errorf("invalid map key: %w", err)
		}
		k, _ := t.(string)
		if _, ok := seen[k]; ok {
			return fmt.Errorf("duplicate map key %q", k)
		}
		seen[k] = struct{}{}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil
		}
	}
	return nil
}

type protoEnum interface {
	fmt.Stringer
	EnumDescriptor() ([]byte, []int)
}

var typeProtoEnum = reflect.TypeFor[protoEnum]()

// enumName returns the name of the enum value rv. Like protojson, it reports
// false for a value of an open enum that has no name, which is written as its
// number instead: its String method would return the number as a name.
func enumName(rv reflect.Value) (string, bool) {
	if e, ok := rv.Interface().(protoreflect.Enum); ok {
		ev := e.Descriptor().Values().ByNumber(e.Number())
		if ev == nil {
			return "", false
		}
		return string(ev.Name()), true
	}
	return rv.Interface().(protoEnum).String(), true
}

var typeProtoMessage = reflect.TypeFor[proto.Message]()

// Delimiter for newline encoded JSON streams.
func (j *JSONPb) Delimiter() []byte {
	return []byte("\n")
}

// convFromType converts a JSON object key to a map key. protojson reads an
// integer key with strconv and not as a JSON number, so "01" is valid and "1e2"
// is not. See parseMapKey for the query parameters.
var (
	convFromType = map[reflect.Kind]reflect.Value{
		reflect.String:  reflect.ValueOf(String),
		reflect.Bool:    reflect.ValueOf(Bool),
		reflect.Float64: reflect.ValueOf(Float64),
		reflect.Float32: reflect.ValueOf(Float32),
		reflect.Int64:   reflect.ValueOf(func(s string) (int64, error) { return strconv.ParseInt(s, 10, 64) }),
		reflect.Int32: reflect.ValueOf(func(s string) (int32, error) {
			v, err := strconv.ParseInt(s, 10, 32)
			return int32(v), err
		}),
		reflect.Uint64: reflect.ValueOf(func(s string) (uint64, error) { return strconv.ParseUint(s, 10, 64) }),
		reflect.Uint32: reflect.ValueOf(func(s string) (uint32, error) {
			v, err := strconv.ParseUint(s, 10, 32)
			return uint32(v), err
		}),
		reflect.Slice: reflect.ValueOf(Bytes),
	}
)
