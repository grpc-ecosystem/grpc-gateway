package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	field_mask "google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
)

func newFieldMask(paths ...string) *field_mask.FieldMask {
	return &field_mask.FieldMask{Paths: paths}
}

func TestFieldMaskFromRequestBody(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    string
		msg      proto.Message
		expected *field_mask.FieldMask
	}{
		{
			name:     "empty",
			expected: newFieldMask(),
		},
		{
			name:     "empty object",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{}`,
			expected: newFieldMask(),
		},
		{
			name:     "empty object with whitespace",
			msg:      &examplepb.ABitOfEverything{},
			input:    " {} \n",
			expected: newFieldMask(),
		},
		{
			name:     "EmptyMessage",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{"oneof_empty": {}}`,
			expected: newFieldMask("oneof_empty"),
		},
		{
			name:     "simple",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{"uuid":"1234", "floatValue":3.14}`,
			expected: newFieldMask("uuid", "float_value"),
		},
		{
			name:     "NonStandardMessage",
			msg:      &examplepb.NonStandardMessage{},
			input:    `{"id":"foo", "thing":{"subThing":{"sub_value":"bar"}}}`,
			expected: newFieldMask("id", "thing.subThing.sub_value"),
		},
		{
			name:     "NonStandardMessageWithJSONNames",
			msg:      &examplepb.NonStandardMessageWithJSONNames{},
			input:    `{"ID":"foo", "Thingy":{"SubThing":{"sub_Value":"bar"}}}`,
			expected: newFieldMask("id", "thing.subThing.sub_value"),
		},
		{
			name: "nested",

			msg:      &examplepb.ABitOfEverything{},
			input:    `{"single_nested": {"name":"bob", "amount": 2}, "uuid":"1234"}`,
			expected: newFieldMask("single_nested.name", "single_nested.amount", "uuid"),
		},
		{
			name:     "struct body",
			msg:      &structpb.Struct{},
			input:    `{"profile":{"name":"Ada"},"settings":{}}`,
			expected: newFieldMask("profile.name", "settings"),
		},
		{
			name:     "struct body with fields key",
			msg:      &structpb.Struct{},
			input:    `{"fields":{"name":"Ada"}}`,
			expected: newFieldMask("fields.name"),
		},
		{
			name:     "value body",
			msg:      &structpb.Value{},
			input:    `{"profile":{"name":"Ada"},"tags":["a"]}`,
			expected: newFieldMask("profile.name", "tags"),
		},
		{
			name:     "empty struct body",
			msg:      &structpb.Struct{},
			input:    `{}`,
			expected: newFieldMask(),
		},
		{
			name:     "struct",
			msg:      &examplepb.NonStandardMessage{},
			input:    `{"struct_field": {"name":{"first": "bob"}, "amount": 2}}`,
			expected: newFieldMask("struct_field.name.first", "struct_field.amount"),
		},
		{
			name:     "NonStandardMessageWithJSONNamesForStruct",
			msg:      &examplepb.NonStandardMessage{},
			input:    `{"lineNum": 123, "structField": {"name":"bob"}}`,
			expected: newFieldMask("line_num", "struct_field.name"),
		},
		{
			name:     "value",
			msg:      &examplepb.NonStandardMessage{},
			input:    `{"value_field": {"name":{"first": "bob"}, "amount": 2}}`,
			expected: newFieldMask("value_field.name.first", "value_field.amount"),
		},
		{
			name: "map",

			msg:      &examplepb.ABitOfEverything{},
			input:    `{"mapped_string_value": {"a": "x"}}`,
			expected: newFieldMask("mapped_string_value"),
		},
		{
			name:     "deeply-nested",
			msg:      &examplepb.NestedOuter{},
			input:    `{"one":{"two":{"three":{"a":true, "b":false}}}}`,
			expected: newFieldMask("one.two.three.a", "one.two.three.b"),
		},
		{
			name: "complex",
			input: `
			{
				"single_nested": {
					"name": "bar",
					"amount": 10,
					"ok": "TRUE"
				},
				"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
				"nested": [
					{
						"name": "bar",
						"amount": 10
					},
					{
						"name": "baz",
						"amount": 20
					}
				],
				"float_value": 1.5,
				"double_value": 2.5,
				"int64_value": 4294967296,
				"int64_override_type": 12345,
				"int32_value": -2147483648,
				"uint64_value": 9223372036854775807,
				"uint32_value": 4294967295,
				"fixed64_value": 9223372036854775807,
				"fixed32_value": 4294967295,
				"sfixed64_value": -4611686018427387904,
				"sfixed32_value": 2147483647,
				"sint64_value": 4611686018427387903,
				"sint32_value": 2147483647,
				"bool_value": true,
				"string_value": "strprefix/foo",
				"bytes_value": "132456",
				"enum_value": "ONE",
				"oneof_string": "x",
				"nonConventionalNameValue": "camelCase",
				"timestamp_value": "2016-05-10T10:19:13.123Z",
				"enum_value_annotation": "ONE",
				"nested_annotation": {
					"name": "hoge",
					"amount": 10
				}
			}
`,
			msg: &examplepb.ABitOfEverything{},

			expected: newFieldMask(
				"single_nested.name",
				"single_nested.amount",
				"single_nested.ok",
				"uuid",
				"float_value",
				"double_value",
				"int64_value",
				"int64_override_type",
				"int32_value",
				"uint64_value",
				"uint32_value",
				"fixed64_value",
				"fixed32_value",
				"sfixed64_value",
				"sfixed32_value",
				"sint64_value",
				"sint32_value",
				"bool_value",
				"string_value",
				"bytes_value",
				"enum_value",
				"oneof_string",
				"nonConventionalNameValue",
				"timestamp_value",
				"enum_value_annotation",
				"nested_annotation.name",
				"nested_annotation.amount",
				"nested",
			),
		},
		{
			name:     "protobuf-any",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{"anytype":{"@type": "xx.xx/examplepb.NestedOuter", "one":{"two":{"three":{"a":true, "b":false}}}}}`,
			expected: newFieldMask("anytype"), //going deeper makes no sense
		},
		{
			name:     "repeated-protobuf-any",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{"repeated_anytype":[{"@type": "xx.xx/examplepb.NestedOuter", "one":{"two":{"three":{"a":true, "b":false}}}}]}`,
			expected: newFieldMask("repeated_anytype"), //going deeper makes no sense
		},
		{
			name:     "nested-protobuf-any",
			msg:      &examplepb.UpdateMessage{},
			input:    `{"a_bit_of_everything":{"anytype":{"@type": "xx.xx/examplepb.NestedOuter", "one":{"two":{"three":{"a":true, "b":false}}}}}}`,
			expected: newFieldMask("a_bit_of_everything.anytype"),
		},
		{
			name:     "null protobuf-any",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{"anytype": null}`,
			expected: newFieldMask("anytype"),
		},
		{
			name:     "empty protobuf-any",
			msg:      &examplepb.ABitOfEverything{},
			input:    `{"anytype": {}}`,
			expected: newFieldMask("anytype"),
		},
		{
			name:     "nested null protobuf-any",
			msg:      &examplepb.UpdateMessage{},
			input:    `{"a_bit_of_everything":{"anytype": null}}`,
			expected: newFieldMask("a_bit_of_everything.anytype"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := FieldMaskFromRequestBody(bytes.NewReader([]byte(tc.input)), tc.msg)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if diff := cmp.Diff(tc.expected, actual, protocmp.Transform(), cmpopts.SortSlices(func(x, y string) bool {
				return x < y
			})); diff != "" {
				t.Errorf("field masks differed:\n%s", diff)
			}
		})
	}
}

func TestFieldMaskRepeatedFieldsLast(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    string
		expected *field_mask.FieldMask
	}{
		{
			name:  "map",
			input: `{"mapped_string_value": {"a": "x"}, "repeated_string_value": {"b": "y"}, "uuid":"1234"}`,
			expected: &field_mask.FieldMask{
				Paths: []string{
					"mapped_string_value",
					"repeated_string_value",
					"uuid",
				},
			},
		},
		{
			name: "slice",
			input: `
			{
				"nested": [
					{
						"name": "bar",
						"amount": 10
					},
					{
						"name": "baz",
						"amount": 20
					}
				],
				"nested_annotation": [
					{
						"name": "foo",
						"amount": 100
					},
					{
						"name": "widget",
						"amount": 200
					}
				],
				"uuid":"1234"
			}`,
			expected: &field_mask.FieldMask{
				Paths: []string{
					"nested",
					"nested_annotation",
					"uuid",
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := FieldMaskFromRequestBody(bytes.NewReader([]byte(tc.input)), &examplepb.ABitOfEverything{})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if diff := cmp.Diff(tc.expected, actual, protocmp.Transform()); diff != "" {
				t.Errorf("field masks differed:\n%s", diff)
			}
		})
	}
}

func TestFieldMaskErrors(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input       string
		expectedErr error
	}{
		{
			name:        "object under scalar",
			input:       `{"uuid": {"a": "x"}}`,
			expectedErr: errors.New("JSON structure did not match request type"),
		},
		{
			name:        "object without @type under protobuf-any",
			input:       `{"anytype": {"one": "x"}}`,
			expectedErr: errors.New(`could not find field @type in "anytype" in message "grpc.gateway.runtime.internal.examplepb.ABitOfEverything"`),
		},
		{
			name:        "scalar under protobuf-any",
			input:       `{"anytype": "xx.xx/examplepb.NestedOuter"}`,
			expectedErr: errors.New(`could not find field @type in "anytype" in message "grpc.gateway.runtime.internal.examplepb.ABitOfEverything"`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := FieldMaskFromRequestBody(bytes.NewReader([]byte(tc.input)), &examplepb.ABitOfEverything{})
			if err.Error() != tc.expectedErr.Error() {
				t.Fatalf("errors did not match: got %q, wanted %q", err, tc.expectedErr)
			}
		})
	}
}

// TestFieldMaskFromRequestBodyDeeplyNestedStruct checks that a deeply nested
// google.protobuf.Struct value, whose nesting depth is attacker controlled,
// still yields the single expected leaf path. It also guards against the
// quadratic path building that previously allocated on the order of depth^2.
func TestFieldMaskFromRequestBodyDeeplyNestedStruct(t *testing.T) {
	const depth = 1000
	var sb strings.Builder
	sb.WriteString(`{"struct_field":`)
	for i := 0; i < depth; i++ {
		sb.WriteString(`{"a":`)
	}
	sb.WriteString(`"leaf"`)
	sb.WriteString(strings.Repeat("}", depth))
	sb.WriteString("}")

	fm, err := FieldMaskFromRequestBody(bytes.NewReader([]byte(sb.String())), &examplepb.NonStandardMessage{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "struct_field" + strings.Repeat(".a", depth)
	expected := newFieldMask(want)
	if !cmp.Equal(fm.GetPaths(), expected.GetPaths()) {
		t.Fatalf("unexpected paths: got %d paths, first %q", len(fm.GetPaths()), func() string {
			if len(fm.GetPaths()) > 0 {
				return fm.GetPaths()[0]
			}
			return ""
		}())
	}
}

// TestFieldMaskFromRequestBodyPathSizeLimit checks that a long key above many
// leaves cannot make the generated paths grow with the product of the two.
func TestFieldMaskFromRequestBodyPathSizeLimit(t *testing.T) {
	// object returns {"<keyLen bytes>":{"k0":1,...}} with the given number of leaves.
	object := func(keyLen, leaves int) string {
		var sb strings.Builder
		sb.WriteString(`{"` + strings.Repeat("a", keyLen) + `":{`)
		for i := 0; i < leaves; i++ {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `"k%d":1`, i)
		}
		sb.WriteString("}}")
		return sb.String()
	}

	for _, tc := range []struct {
		name      string
		input     string
		wantPaths int
		wantErr   bool
	}{
		{
			name:    "long key in a Struct",
			input:   `{"struct_field":` + object(10000, 1000) + `}`,
			wantErr: true,
		},
		{
			name:    "long key in a Value",
			input:   `{"value_field":` + object(10000, 1000) + `}`,
			wantErr: true,
		},
		{
			name:      "large body with more than the minimum of path bytes",
			input:     `{"struct_field":` + object(40, 100000) + `}`,
			wantPaths: 100000,
		},
		{
			name:      "one long path",
			input:     `{"struct_field":` + object(1<<20, 1) + `}`,
			wantPaths: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fm, err := FieldMaskFromRequestBody(strings.NewReader(tc.input), &examplepb.NonStandardMessage{})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "field mask paths are too long") {
					t.Fatalf("got error %v and %d paths, want a path size error", err, len(fm.GetPaths()))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := len(fm.GetPaths()); got != tc.wantPaths {
				t.Fatalf("got %d paths, want %d", got, tc.wantPaths)
			}
		})
	}
}

// avoid compiler optimising benchmark away
var result *field_mask.FieldMask

func BenchmarkABEFieldMaskFromRequestBody(b *testing.B) {
	input := `{` +
		`"single_nested":				{"name": "bar",` +
		`                           	 "amount": 10,` +
		`                           	 "ok": "TRUE"},` +
		`"uuid":						"6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",` +
		`"nested": 						[{"name": "bar",` +
		`								  "amount": 10},` +
		`								 {"name": "baz",` +
		`								  "amount": 20}],` +
		`"float_value":             	1.5,` +
		`"double_value":            	2.5,` +
		`"int64_value":             	4294967296,` +
		`"uint64_value":            	9223372036854775807,` +
		`"int32_value":             	-2147483648,` +
		`"fixed64_value":           	9223372036854775807,` +
		`"fixed32_value":           	4294967295,` +
		`"bool_value":              	true,` +
		`"string_value":            	"strprefix/foo",` +
		`"bytes_value":					"132456",` +
		`"uint32_value":            	4294967295,` +
		`"enum_value":     		        "ONE",` +
		`"path_enum_value":	    	    "DEF",` +
		`"nested_path_enum_value":  	"JKL",` +
		`"sfixed32_value":          	2147483647,` +
		`"sfixed64_value":          	-4611686018427387904,` +
		`"sint32_value":            	2147483647,` +
		`"sint64_value":            	4611686018427387903,` +
		`"repeated_string_value": 		["a", "b", "c"],` +
		`"oneof_value":					{"oneof_string":"x"},` +
		`"map_value": 					{"a": "ONE",` +
		`								 "b": "ZERO"},` +
		`"mapped_string_value": 		{"a": "x",` +
		`								 "b": "y"},` +
		`"mapped_nested_value": 		{"a": {"name": "x", "amount": 1},` +
		`								 "b": {"name": "y", "amount": 2}},` +
		`"nonConventionalNameValue":	"camelCase",` +
		`"timestamp_value":				"2016-05-10T10:19:13.123Z",` +
		`"repeated_enum_value":			["ONE", "ZERO"],` +
		`"repeated_enum_annotation":	 ["ONE", "ZERO"],` +
		`"enum_value_annotation": 		"ONE",` +
		`"repeated_string_annotation":	["a", "b"],` +
		`"repeated_nested_annotation": 	[{"name": "hoge",` +
		`								  "amount": 10},` +
		`								 {"name": "fuga",` +
		`								  "amount": 20}],` +
		`"nested_annotation": 			{"name": "hoge",` +
		`								 "amount": 10},` +
		`"int64_override_type":			12345` +
		`}`
	var r *field_mask.FieldMask
	var err error
	for i := 0; i < b.N; i++ {
		r, err = FieldMaskFromRequestBody(bytes.NewReader([]byte(input)), nil)
	}
	if err != nil {
		b.Error(err)
	}
	result = r
}

func BenchmarkNonStandardFieldMaskFromRequestBody(b *testing.B) {
	input := `{` +
		`"id":			"foo",` +
		`"Num": 		2,` +
		`"line_num": 	3,` +
		`"langIdent":	"bar",` +
		`"STATUS": 		"baz"` +
		`}`
	var r *field_mask.FieldMask
	var err error
	for i := 0; i < b.N; i++ {
		r, err = FieldMaskFromRequestBody(bytes.NewReader([]byte(input)), nil)
	}
	if err != nil {
		b.Error(err)
	}
	result = r
}
