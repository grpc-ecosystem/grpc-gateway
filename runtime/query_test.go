package runtime_test

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	field_mask "google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func BenchmarkPopulateQueryParameters(b *testing.B) {
	timeT := time.Date(2016, time.December, 15, 12, 23, 32, 49, time.UTC)
	timeStr := timeT.Format(time.RFC3339Nano)

	durationT := 13 * time.Hour
	durationStr := durationT.String()

	fieldmaskStr := "float_value,double_value"

	msg := &examplepb.Proto3Message{}
	values := url.Values{
		"float_value":            {"1.5"},
		"double_value":           {"2.5"},
		"int64_value":            {"-1"},
		"int32_value":            {"-2"},
		"uint64_value":           {"3"},
		"uint32_value":           {"4"},
		"bool_value":             {"true"},
		"string_value":           {"str"},
		"bytes_value":            {"Ynl0ZXM="},
		"repeated_value":         {"a", "b", "c"},
		"enum_value":             {"1"},
		"repeated_enum":          {"1", "2", "0"},
		"timestamp_value":        {timeStr},
		"duration_value":         {durationStr},
		"fieldmask_value":        {fieldmaskStr},
		"optional_string_value":  {"optional-str"},
		"wrapper_float_value":    {"1.5"},
		"wrapper_double_value":   {"2.5"},
		"wrapper_int64_value":    {"-1"},
		"wrapper_int32_value":    {"-2"},
		"wrapper_u_int64_value":  {"3"},
		"wrapper_u_int32_value":  {"4"},
		"wrapper_bool_value":     {"true"},
		"wrapper_string_value":   {"str"},
		"wrapper_bytes_value":    {"Ynl0ZXM="},
		"map_value[key]":         {"value"},
		"map_value[second]":      {"bar"},
		"map_value[third]":       {"zzz"},
		"map_value[fourth]":      {""},
		`map_value[~!@#$%^&*()]`: {"value"},
		"map_value2[key]":        {"-2"},
		"map_value3[-2]":         {"value"},
		"map_value4[key]":        {"-1"},
		"map_value5[-1]":         {"value"},
		"map_value6[key]":        {"3"},
		"map_value7[3]":          {"value"},
		"map_value8[key]":        {"4"},
		"map_value9[4]":          {"value"},
		"map_value10[key]":       {"1.5"},
		"map_value11[1.5]":       {"value"},
		"map_value12[key]":       {"2.5"},
		"map_value13[2.5]":       {"value"},
		"map_value14[key]":       {"true"},
		"map_value15[true]":      {"value"},
	}
	filter := utilities.NewDoubleArray([][]string{
		{"bool_value"}, {"repeated_value"},
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = runtime.PopulateQueryParameters(msg, values, filter)
	}
}

// sameError reports whether got and want carry the same message, treating the
// two spaces protobuf-go uses in the "proto:" prefix of its own errors as
// equal. protobuf-go picks between U+0020 and U+00A0 from a hash of the binary
// deliberately, to discourage comparing its errors as strings; an expectation
// below that quotes an error from protojson would otherwise pass under one
// build and fail under another.
func sameError(got, want error) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	unstableSpace := strings.NewReplacer("\u00a0", " ")
	return unstableSpace.Replace(got.Error()) == unstableSpace.Replace(want.Error())
}

func TestPopulateParameters(t *testing.T) {
	timeT := time.Date(2016, time.December, 15, 12, 23, 32, 49, time.UTC)
	timeStr := timeT.Format(time.RFC3339Nano)
	timePb := timestamppb.New(timeT)

	durationT := 13 * time.Hour
	durationStr := durationT.String()
	durationPb := durationpb.New(durationT)

	optionalStr := "str"
	fieldmaskStr := "float_value,double_value"
	fieldmaskPb := &field_mask.FieldMask{Paths: []string{"float_value", "double_value"}}

	structValueJsonStrings := []string{`{"a":{"b":1}}`, `""`, "{}", "[]", "true", "0"}
	structValueValues := make([]*structpb.Value, len(structValueJsonStrings))
	for i := range structValueValues {
		structValueValues[i] = &structpb.Value{}
		err := structValueValues[i].UnmarshalJSON([]byte(structValueJsonStrings[i]))
		if err != nil {
			t.Errorf("build struct.Value value failed: %s", err.Error())
		}
	}
	structJsonStrings := []string{`{"a":{"b":1}}`, "{}", `{"c":[1,2],"d":[{"e":1,"f":{}}]}`}
	structValues := make([]*structpb.Struct, len(structJsonStrings))
	for i := range structValues {
		structValues[i] = &structpb.Struct{}
		err := structValues[i].UnmarshalJSON([]byte(structJsonStrings[i]))
		if err != nil {
			t.Errorf("build struct.Struct value failed: %s", err.Error())
		}
	}

	for i, spec := range []struct {
		values  url.Values
		filter  *utilities.DoubleArray
		want    proto.Message
		wanterr error
	}{
		{
			values: url.Values{
				"float_value":            {"1.5"},
				"double_value":           {"2.5"},
				"int64_value":            {"-1"},
				"int32_value":            {"-2"},
				"uint64_value":           {"3"},
				"uint32_value":           {"4"},
				"bool_value":             {"true"},
				"string_value":           {"str"},
				"bytes_value":            {"YWJjMTIzIT8kKiYoKSctPUB-"},
				"repeated_value":         {"a", "b", "c"},
				"optional_value":         {optionalStr},
				"repeated_message":       {"1", "2", "3"},
				"enum_value":             {"1"},
				"repeated_enum":          {"1", "2", "0"},
				"timestamp_value":        {timeStr},
				"duration_value":         {durationStr},
				"fieldmask_value":        {fieldmaskStr},
				"wrapper_float_value":    {"1.5"},
				"wrapper_double_value":   {"2.5"},
				"wrapper_int64_value":    {"-1"},
				"wrapper_int32_value":    {"-2"},
				"wrapper_u_int64_value":  {"3"},
				"wrapper_u_int32_value":  {"4"},
				"wrapper_bool_value":     {"true"},
				"wrapper_string_value":   {"str"},
				"wrapper_bytes_value":    {"YWJjMTIzIT8kKiYoKSctPUB-"},
				"map_value[key]":         {"value"},
				"map_value[second]":      {"bar"},
				"map_value[third]":       {"zzz"},
				"map_value[fourth]":      {""},
				`map_value[~!@#$%^&*()]`: {"value"},
				"map_value2[key]":        {"-2"},
				"map_value3[-2]":         {"value"},
				"map_value4[key]":        {"-1"},
				"map_value5[-1]":         {"value"},
				"map_value6[key]":        {"3"},
				"map_value7[3]":          {"value"},
				"map_value8[key]":        {"4"},
				"map_value9[4]":          {"value"},
				"map_value10[key]":       {"1.5"},
				"map_value11[1.5]":       {"value"},
				"map_value12[key]":       {"2.5"},
				"map_value13[2.5]":       {"value"},
				"map_value14[key]":       {"true"},
				"map_value15[true]":      {"value"},
				"map_value16[key]":       {"2"},
				"struct_value_value":     {structValueJsonStrings[0]},
				"struct_value":           {structJsonStrings[0]},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				FloatValue:         1.5,
				DoubleValue:        2.5,
				Int64Value:         -1,
				Int32Value:         -2,
				Uint64Value:        3,
				Uint32Value:        4,
				BoolValue:          true,
				StringValue:        "str",
				BytesValue:         []byte("abc123!?$*&()'-=@~"),
				RepeatedValue:      []string{"a", "b", "c"},
				OptionalValue:      &optionalStr,
				RepeatedMessage:    []*wrapperspb.UInt64Value{{Value: 1}, {Value: 2}, {Value: 3}},
				EnumValue:          examplepb.EnumValue_Y,
				RepeatedEnum:       []examplepb.EnumValue{examplepb.EnumValue_Y, examplepb.EnumValue_Z, examplepb.EnumValue_X},
				TimestampValue:     timePb,
				DurationValue:      durationPb,
				FieldmaskValue:     fieldmaskPb,
				WrapperFloatValue:  wrapperspb.Float(1.5),
				WrapperDoubleValue: wrapperspb.Double(2.5),
				WrapperInt64Value:  wrapperspb.Int64(-1),
				WrapperInt32Value:  wrapperspb.Int32(-2),
				WrapperUInt64Value: wrapperspb.UInt64(3),
				WrapperUInt32Value: wrapperspb.UInt32(4),
				WrapperBoolValue:   wrapperspb.Bool(true),
				WrapperStringValue: wrapperspb.String("str"),
				WrapperBytesValue:  wrapperspb.Bytes([]byte("abc123!?$*&()'-=@~")),
				MapValue: map[string]string{
					"key":         "value",
					"second":      "bar",
					"third":       "zzz",
					"fourth":      "",
					`~!@#$%^&*()`: "value",
				},
				MapValue2:        map[string]int32{"key": -2},
				MapValue3:        map[int32]string{-2: "value"},
				MapValue4:        map[string]int64{"key": -1},
				MapValue5:        map[int64]string{-1: "value"},
				MapValue6:        map[string]uint32{"key": 3},
				MapValue7:        map[uint32]string{3: "value"},
				MapValue8:        map[string]uint64{"key": 4},
				MapValue9:        map[uint64]string{4: "value"},
				MapValue10:       map[string]float32{"key": 1.5},
				MapValue12:       map[string]float64{"key": 2.5},
				MapValue14:       map[string]bool{"key": true},
				MapValue15:       map[bool]string{true: "value"},
				MapValue16:       map[string]*wrapperspb.UInt64Value{"key": {Value: 2}},
				StructValueValue: structValueValues[0],
				StructValue:      structValues[0],
			},
		},
		{
			values: url.Values{
				"floatValue":         {"1.5"},
				"doubleValue":        {"2.5"},
				"int64Value":         {"-1"},
				"int32Value":         {"-2"},
				"uint64Value":        {"3"},
				"uint32Value":        {"4"},
				"boolValue":          {"true"},
				"stringValue":        {"str"},
				"bytesValue":         {"Ynl0ZXM="},
				"repeatedValue":      {"a", "b", "c"},
				"enumValue":          {"1"},
				"repeatedEnum":       {"1", "2", "0"},
				"timestampValue":     {timeStr},
				"durationValue":      {durationStr},
				"fieldmaskValue":     {fieldmaskStr},
				"wrapperFloatValue":  {"1.5"},
				"wrapperDoubleValue": {"2.5"},
				"wrapperInt64Value":  {"-1"},
				"wrapperInt32Value":  {"-2"},
				"wrapperUInt64Value": {"3"},
				"wrapperUInt32Value": {"4"},
				"wrapperBoolValue":   {"true"},
				"wrapperStringValue": {"str"},
				"wrapperBytesValue":  {"Ynl0ZXM="},
				"struct_value_value": {structValueJsonStrings[1]},
				"struct_value":       {structJsonStrings[1]},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				FloatValue:         1.5,
				DoubleValue:        2.5,
				Int64Value:         -1,
				Int32Value:         -2,
				Uint64Value:        3,
				Uint32Value:        4,
				BoolValue:          true,
				StringValue:        "str",
				BytesValue:         []byte("bytes"),
				RepeatedValue:      []string{"a", "b", "c"},
				EnumValue:          examplepb.EnumValue_Y,
				RepeatedEnum:       []examplepb.EnumValue{examplepb.EnumValue_Y, examplepb.EnumValue_Z, examplepb.EnumValue_X},
				TimestampValue:     timePb,
				DurationValue:      durationPb,
				FieldmaskValue:     fieldmaskPb,
				WrapperFloatValue:  wrapperspb.Float(1.5),
				WrapperDoubleValue: wrapperspb.Double(2.5),
				WrapperInt64Value:  wrapperspb.Int64(-1),
				WrapperInt32Value:  wrapperspb.Int32(-2),
				WrapperUInt64Value: wrapperspb.UInt64(3),
				WrapperUInt32Value: wrapperspb.UInt32(4),
				WrapperBoolValue:   wrapperspb.Bool(true),
				WrapperStringValue: wrapperspb.String("str"),
				WrapperBytesValue:  wrapperspb.Bytes([]byte("bytes")),
				StructValueValue:   structValueValues[1],
				StructValue:        structValues[1],
			},
		},
		{
			values: url.Values{
				"enum_value":         {"Z"},
				"repeated_enum":      {"X", "2", "0"},
				"struct_value_value": {structValueJsonStrings[2]},
				"struct_value":       {structJsonStrings[2]},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				EnumValue:        examplepb.EnumValue_Z,
				RepeatedEnum:     []examplepb.EnumValue{examplepb.EnumValue_X, examplepb.EnumValue_Z, examplepb.EnumValue_X},
				StructValueValue: structValueValues[2],
				StructValue:      structValues[2],
			},
		},
		{
			values: url.Values{
				"struct_value_value": {structValueJsonStrings[3]},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				StructValueValue: structValueValues[3],
			},
		},
		{
			values: url.Values{
				"struct_value_value": {structValueJsonStrings[4]},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				StructValueValue: structValueValues[4],
			},
		},
		{
			values: url.Values{
				"struct_value_value": {structValueJsonStrings[5]},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				StructValueValue: structValueValues[5],
			},
		},
		{
			values: url.Values{
				"float_value":    {"1.5"},
				"double_value":   {"2.5"},
				"int64_value":    {"-1"},
				"int32_value":    {"-2"},
				"uint64_value":   {"3"},
				"uint32_value":   {"4"},
				"bool_value":     {"true"},
				"string_value":   {"str"},
				"repeated_value": {"a", "b", "c"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto2Message{
				FloatValue:    proto.Float32(1.5),
				DoubleValue:   proto.Float64(2.5),
				Int64Value:    proto.Int64(-1),
				Int32Value:    proto.Int32(-2),
				Uint64Value:   proto.Uint64(3),
				Uint32Value:   proto.Uint32(4),
				BoolValue:     proto.Bool(true),
				StringValue:   proto.String("str"),
				RepeatedValue: []string{"a", "b", "c"},
			},
		},
		{
			values: url.Values{
				"floatValue":    {"1.5"},
				"doubleValue":   {"2.5"},
				"int64Value":    {"-1"},
				"int32Value":    {"-2"},
				"uint64Value":   {"3"},
				"uint32Value":   {"4"},
				"boolValue":     {"true"},
				"stringValue":   {"str"},
				"repeatedValue": {"a", "b", "c"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto2Message{
				FloatValue:    proto.Float32(1.5),
				DoubleValue:   proto.Float64(2.5),
				Int64Value:    proto.Int64(-1),
				Int32Value:    proto.Int32(-2),
				Uint64Value:   proto.Uint64(3),
				Uint32Value:   proto.Uint32(4),
				BoolValue:     proto.Bool(true),
				StringValue:   proto.String("str"),
				RepeatedValue: []string{"a", "b", "c"},
			},
		},
		{
			values: url.Values{
				"nested.nested.nested.repeated_value": {"a", "b", "c"},
				"nested.nested.nested.string_value":   {"s"},
				"nested.nested.string_value":          {"t"},
				"nested.string_value":                 {"u"},
				"nested.nested.map_value[first]":      {"foo"},
				"nested.nested.map_value[second]":     {"bar"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				Nested: &examplepb.Proto3Message{
					Nested: &examplepb.Proto3Message{
						MapValue: map[string]string{
							"first":  "foo",
							"second": "bar",
						},
						Nested: &examplepb.Proto3Message{
							RepeatedValue: []string{"a", "b", "c"},
							StringValue:   "s",
						},
						StringValue: "t",
					},
					StringValue: "u",
				},
			},
		},
		{
			values: url.Values{
				"oneof_string_value": {"foobar"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				OneofValue: &examplepb.Proto3Message_OneofStringValue{
					OneofStringValue: "foobar",
				},
			},
		},
		{
			values: url.Values{
				"oneofStringValue": {"foobar"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				OneofValue: &examplepb.Proto3Message_OneofStringValue{
					OneofStringValue: "foobar",
				},
			},
		},
		{
			values: url.Values{
				"oneof_bool_value": {"true"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				OneofValue: &examplepb.Proto3Message_OneofBoolValue{
					OneofBoolValue: true,
				},
			},
		},
		{
			values: url.Values{
				"nested_oneof_value_one.int64Value":   {"-1"},
				"nested_oneof_value_one.string_value": {"foo"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				NestedOneofValue: &examplepb.Proto3Message_NestedOneofValueOne{
					NestedOneofValueOne: &examplepb.Proto3Message{
						Int64Value:  -1,
						StringValue: "foo",
					},
				},
			},
		},
		{
			// Error on "null"
			values: url.Values{
				"timestampValue": {"null"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("parsing field \"timestamp_value\": proto: (line 1:1): invalid google.protobuf.Timestamp value \"null\""),
		},
		{
			// Error on "null"
			values: url.Values{
				"durationValue": {"null"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "duration_value": time: invalid duration "null"`),
		},
		{
			// Durations outside the range of time.Duration, in the form
			// protojson writes them
			values: url.Values{
				"durationValue": {"315576000000s"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				DurationValue: &durationpb.Duration{Seconds: 315576000000},
			},
		},
		{
			// Negative fractional durations past that range, too
			values: url.Values{
				"duration_value": {"-315575999999.5s"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				DurationValue: &durationpb.Duration{Seconds: -315575999999, Nanos: -500000000},
			},
		},
		{
			// A fraction of a second finer than a nanosecond cannot be carried
			// by a Duration, and a body is refused it, so a query parameter is
			// too, rather than arriving as a zero duration.
			values: url.Values{
				"durationValue": {"0.0000000001s"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("parsing field \"duration_value\": proto: (line 1:1): invalid google.protobuf.Duration value \"0.0000000001s\""),
		},
		{
			// The tenth digit is refused even where it changes nothing, as in a
			// body, since the value is no longer one protojson writes.
			values: url.Values{
				"durationValue": {"1.0000000000s"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("parsing field \"duration_value\": proto: (line 1:1): invalid google.protobuf.Duration value \"1.0000000000s\""),
		},
		{
			// The unit suffixes time.ParseDuration takes still work: they are
			// not the protobuf JSON form, so protojson never sees them.
			values: url.Values{
				"durationValue": {"1h"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				DurationValue: &durationpb.Duration{Seconds: 3600},
			},
		},
		{
			// Including the ones that end in "s" behind a unit letter.
			values: url.Values{
				"durationValue": {"100ms"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				DurationValue: &durationpb.Duration{Nanos: 100000000},
			},
		},
		{
			// Durations beyond the protobuf range are still rejected, and say
			// so: the value is a well-formed number of seconds, so the old
			// "invalid duration" named the wrong fault.
			values: url.Values{
				"durationValue": {"315576000001s"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("parsing field \"duration_value\": proto: (line 1:1): google.protobuf.Duration value out of range: \"315576000001s\""),
		},
		{
			// Don't allow setting a oneof more than once
			values: url.Values{
				"oneof_bool_value":   {"true"},
				"oneof_string_value": {"foobar"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("field already set for oneof \"oneof_value\""),
		},
		{
			// Don't allow setting a oneof more than once
			values: url.Values{
				"nested_oneof_int32_value":          {"10"},
				"nested_oneof_value_one.int32Value": {"-1"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("field already set for oneof \"nested_oneof_value\""),
		},
		{
			// Don't allow setting a oneof more than once
			values: url.Values{
				"nested_oneof_value_one.int32Value": {"-1"},
				"nested_oneof_int32_value":          {"10"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("field already set for oneof \"nested_oneof_value\""),
		},
		{
			// Error when there are too many values
			values: url.Values{
				"uint64_value": {"1", "2"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("too many values for field \"uint64_value\": 1, 2"),
		},
		{
			// Bind the JSON number forms of an integer that protojson accepts in
			// a request body: an exponent, a fraction the exponent absorbs, a
			// trailing zero fraction, and negative zero for an unsigned field.
			values: url.Values{
				"int32_value":           {"1e2"},
				"int64_value":           {"5.0"},
				"uint32_value":          {"-0"},
				"uint64_value":          {"1.5e1"},
				"enum_value":            {"1e0"},
				"wrapper_int32_value":   {"1E2"},
				"wrapper_u_int64_value": {"1230e-1"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				Int32Value:         100,
				Int64Value:         5,
				Uint32Value:        0,
				Uint64Value:        15,
				EnumValue:          examplepb.EnumValue_Y,
				WrapperInt32Value:  wrapperspb.Int32(100),
				WrapperUInt64Value: wrapperspb.UInt64(123),
			},
		},
		{
			// A JSON number that is not integral is still rejected, for all that
			// an exponent form now binds.
			values: url.Values{
				"int32_value": {"2.1"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "int32_value": strconv.ParseInt: parsing "2.1": invalid syntax`),
		},
		{
			// An exponent form out of range for the field is rejected rather
			// than rounded into range through a float64.
			values: url.Values{
				"int32_value": {"2.147483648e9"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "int32_value": strconv.ParseInt: parsing "2147483648": value out of range`),
		},
		{
			// Reject a leading plus on an integer; proto3 JSON requires a JSON
			// number, which allows only a leading minus.
			values: url.Values{
				"int64_value": {"+1"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "int64_value": invalid syntax "+1"`),
		},
		{
			// Reject leading zeroes on an integer; a JSON number's integer part
			// is a single zero or a non-zero digit followed by any digits.
			values: url.Values{
				"uint32_value": {"010"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "uint32_value": invalid syntax "010"`),
		},
		{
			// An integer map key is a JSON object member name, not a JSON
			// number: protojson reads it with strconv.ParseInt, so a leading
			// plus and leading zeroes are valid in a key where they are not
			// valid in a value.
			values: url.Values{
				"map_value3[+1]":  {"a"},
				"map_value5[-01]": {"b"},
				"map_value9[010]": {"c"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				MapValue3: map[int32]string{1: "a"},
				MapValue5: map[int64]string{-1: "b"},
				MapValue9: map[uint64]string{10: "c"},
			},
		},
		{
			// Conversely an exponent form is not valid in a key, for all that
			// it is valid in a value.
			values: url.Values{
				"map_value3[1e0]": {"a"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing map key "map_value3": strconv.ParseInt: parsing "1e0": invalid syntax`),
		},
		{
			// Nor is negative zero valid in an unsigned key, for all that it is
			// valid in an unsigned value.
			values: url.Values{
				"map_value7[-0]": {"a"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing map key "map_value7": strconv.ParseUint: parsing "-0": invalid syntax`),
		},
		{
			// Error when dereferencing a list of messages
			values: url.Values{
				"repeated_message.value": {"1"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("invalid path: \"repeated_message\" is not a message"),
		},
		{
			// A fraction of a second past the ninth digit cannot be carried by a
			// Timestamp, and a body is refused it, so a query parameter is too,
			// rather than arriving with the digit silently dropped.
			values: url.Values{
				"timestampValue": {"2024-01-02T03:04:05.1234567890Z"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("parsing field \"timestamp_value\": proto: (line 1:1): invalid google.protobuf.Timestamp value \"2024-01-02T03:04:05.1234567890Z\""),
		},
		{
			// Nine digits are carried whole.
			values: url.Values{
				"timestampValue": {"2024-01-02T03:04:05.123456789Z"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				TimestampValue: &timestamppb.Timestamp{Seconds: 1704164645, Nanos: 123456789},
			},
		},
		{
			// A year before 0001 is out of the Timestamp range, reported now by
			// protojson, so a body and a query parameter name it the same way.
			values: url.Values{
				"timestampValue": {"0000-01-01T00:00:00.00Z"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New("parsing field \"timestamp_value\": proto: (line 1:1): google.protobuf.Timestamp value out of range: \"0000-01-01T00:00:00.00Z\""),
		},
		{
			// Reject numeric enum values outside the int32 range instead of
			// truncating them to an in-range value (e.g. 2^32 -> 0).
			values: url.Values{
				"enum_value": {"4294967296"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "enum_value": "4294967296" is not a valid value`),
		},
		{
			// Reject hexadecimal float spellings that strconv.ParseFloat accepts
			// but proto3 JSON (the request body) does not.
			values: url.Values{
				"double_value": {"0x1p4"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "double_value": invalid syntax "0x1p4"`),
		},
		{
			// Reject the alternate infinity spelling; only "Infinity",
			// "-Infinity" and "NaN" are valid per the proto3 JSON mapping.
			values: url.Values{
				"float_value": {"Inf"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "float_value": invalid syntax "Inf"`),
		},
		{
			// Reject a leading plus; proto3 JSON requires a JSON number, which
			// allows only a leading minus.
			values: url.Values{
				"double_value": {"+1.5"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "double_value": invalid syntax "+1.5"`),
		},
		{
			// Reject a bare leading point; a JSON number needs an integer part.
			values: url.Values{
				"double_value": {".5"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "double_value": invalid syntax ".5"`),
		},
		{
			// Reject a trailing point; a JSON number needs at least one digit
			// after the point.
			values: url.Values{
				"float_value": {"5."},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "float_value": invalid syntax "5."`),
		},
		{
			// Reject leading zeroes; a JSON number's integer part is either a
			// single zero or starts with a non-zero digit.
			values: url.Values{
				"double_value": {"01"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "double_value": invalid syntax "01"`),
		},
		{
			// A plain JSON number still binds, exponent and all.
			values: url.Values{
				"double_value": {"-1.5e2"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				DoubleValue: -150,
			},
		},
		{
			// Reject the map syntax on a repeated field instead of binding the
			// bracket content as an extra element (["a"], not ["0", "a"]).
			values: url.Values{
				"repeated_value[0]": {"a"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`field "repeated_value" is not a map`),
		},
		{
			// Reject the map syntax on a singular field
			values: url.Values{
				"string_value[key]": {"value"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`field "string_value" is not a map`),
		},
		{
			// Bind the map syntax on a repeated field of key/value messages,
			// with one entry per value
			values: url.Values{
				"repeated_key_value[foobar]": {"hello", "world"},
			},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				RepeatedKeyValue: []*examplepb.KeyValue{
					{Key: "foobar", Value: "hello"},
					{Key: "foobar", Value: "world"},
				},
			},
		},
		{
			// Reject the map syntax on a repeated field of other messages
			values: url.Values{
				"repeated_message[key]": {"1"},
			},
			filter:  utilities.NewDoubleArray(nil),
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`field "repeated_message" is not a map`),
		},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			msg := spec.want.ProtoReflect().New().Interface()
			err := runtime.PopulateQueryParameters(msg, spec.values, spec.filter)
			if spec.wanterr != nil {
				if !sameError(err, spec.wanterr) {
					t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v) failed with %q; want error %q", spec.values, spec.filter, err, spec.wanterr)
				}
				return
			}

			if err != nil {
				t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v) failed with %v; want success", spec.values, spec.filter, err)
				return
			}
			if diff := cmp.Diff(spec.want, msg, protocmp.Transform()); diff != "" {
				t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v): %s", spec.values, spec.filter, diff)
			}
		})
	}
}

func TestPopulateParametersEmptyMessage(t *testing.T) {
	for _, spec := range []struct {
		name    string
		values  url.Values
		want    proto.Message
		wanterr error
	}{
		{
			name:   "empty value",
			values: url.Values{"oneof_empty": {""}},
			want: &examplepb.ABitOfEverything{
				OneofValue: &examplepb.ABitOfEverything_OneofEmpty{OneofEmpty: &emptypb.Empty{}},
			},
		},
		{
			name:   "empty JSON object",
			values: url.Values{"oneof_empty": {"{}"}},
			want: &examplepb.ABitOfEverything{
				OneofValue: &examplepb.ABitOfEverything_OneofEmpty{OneofEmpty: &emptypb.Empty{}},
			},
		},
		{
			name:   "JSON name",
			values: url.Values{"oneofEmpty": {""}},
			want: &examplepb.ABitOfEverything{
				OneofValue: &examplepb.ABitOfEverything_OneofEmpty{OneofEmpty: &emptypb.Empty{}},
			},
		},
		{
			name:    "value with content",
			values:  url.Values{"oneof_empty": {"true"}},
			want:    &examplepb.ABitOfEverything{},
			wanterr: errors.New(`parsing field "oneof_empty": expected an empty value or "{}", got "true"`),
		},
	} {
		t.Run(spec.name, func(t *testing.T) {
			msg := spec.want.ProtoReflect().New().Interface()
			err := runtime.PopulateQueryParameters(msg, spec.values, utilities.NewDoubleArray(nil))
			if spec.wanterr != nil {
				if !sameError(err, spec.wanterr) {
					t.Errorf("runtime.PopulateQueryParameters(msg, %v, _) failed with %q; want error %q", spec.values, err, spec.wanterr)
				}
				return
			}

			if err != nil {
				t.Errorf("runtime.PopulateQueryParameters(msg, %v, _) failed with %v; want success", spec.values, err)
				return
			}
			if diff := cmp.Diff(spec.want, msg, protocmp.Transform()); diff != "" {
				t.Errorf("runtime.PopulateQueryParameters(msg, %v, _): %s", spec.values, diff)
			}
		})
	}
}

func TestPopulateParametersFieldMask(t *testing.T) {
	for _, spec := range []struct {
		name    string
		values  url.Values
		want    proto.Message
		wanterr error
	}{
		{
			name:   "paths",
			values: url.Values{"fieldmask_value": {"float_value,double_value"}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"float_value", "double_value"}},
			},
		},
		{
			name:   "camelCase paths are converted to snake_case",
			values: url.Values{"fieldmask_value": {"floatValue,doubleValue"}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"float_value", "double_value"}},
			},
		},
		{
			name:   "camelCase nested path segments are converted to snake_case",
			values: url.Values{"fieldmaskValue": {"nestedField.innerValue"}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"nested_field.inner_value"}},
			},
		},
		{
			name:   "mixed camelCase and snake_case paths",
			values: url.Values{"fieldmask_value": {"floatValue,double_value"}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"float_value", "double_value"}},
			},
		},
		{
			name:   "empty value",
			values: url.Values{"fieldmask_value": {""}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{},
			},
		},
		{
			name:   "JSON name with empty value",
			values: url.Values{"fieldmaskValue": {""}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{},
			},
		},
		{
			// A blank value holds no path, as it does in a request body, rather
			// than one path that is a space.
			name:   "whitespace-only value",
			values: url.Values{"fieldmask_value": {" "}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{},
			},
		},
		{
			name:   "surrounding whitespace is trimmed",
			values: url.Values{"fieldmask_value": {" float_value,double_value "}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"float_value", "double_value"}},
			},
		},
		{
			// Only the value as a whole is trimmed, which is what protojson
			// does. A space next to a separator is part of the path beside it,
			// and makes that path invalid here as it does in a request body.
			name:    "a space after a separator",
			values:  url.Values{"fieldmask_value": {"float_value, double_value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: " double_value"`),
		},
		{
			name:    "a space before a separator",
			values:  url.Values{"fieldmask_value": {"float_value ,double_value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "float_value "`),
		},
		{
			// An empty path would reach the backend in a mask the same request
			// would be refused for in its body.
			name:    "an empty path between separators",
			values:  url.Values{"fieldmask_value": {"float_value,,double_value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: ""`),
		},
		{
			name:    "an empty trailing path",
			values:  url.Values{"fieldmask_value": {"float_value,"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: ""`),
		},
		{
			name:    "an empty path segment",
			values:  url.Values{"fieldmask_value": {"nested_field..inner_value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "nested_field..inner_value"`),
		},
		{
			name:    "a path carrying a space",
			values:  url.Values{"fieldmask_value": {"float value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "float value"`),
		},
		{
			name:    "a path carrying punctuation",
			values:  url.Values{"fieldmask_value": {"float-value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "float-value"`),
		},
		{
			name:    "a path starting with a digit",
			values:  url.Values{"fieldmask_value": {"1float_value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "1float_value"`),
		},
		{
			name:   "a wildcard",
			values: url.Values{"fieldmask_value": {"*"}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"*"}},
			},
		},
		{
			name:   "a wildcard between paths",
			values: url.Values{"fieldmask_value": {"floatValue,*,double_value"}},
			want: &examplepb.Proto3Message{
				FieldmaskValue: &field_mask.FieldMask{Paths: []string{"float_value", "*", "double_value"}},
			},
		},
		{
			name:    "an invalid path after a wildcard",
			values:  url.Values{"fieldmask_value": {"*,float value"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "float value"`),
		},
		{
			name:    "a space before a wildcard",
			values:  url.Values{"fieldmask_value": {"float_value, *"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: " *"`),
		},
		{
			name:    "a double wildcard",
			values:  url.Values{"fieldmask_value": {"**"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "**"`),
		},
		{
			name:    "a wildcard path segment",
			values:  url.Values{"fieldmask_value": {"nested_field.*"}},
			want:    &examplepb.Proto3Message{},
			wanterr: errors.New(`parsing field "fieldmask_value": google.protobuf.FieldMask.paths contains invalid path: "nested_field.*"`),
		},
	} {
		t.Run(spec.name, func(t *testing.T) {
			msg := spec.want.ProtoReflect().New().Interface()
			err := runtime.PopulateQueryParameters(msg, spec.values, utilities.NewDoubleArray(nil))
			if spec.wanterr != nil {
				if err == nil || err.Error() != spec.wanterr.Error() {
					t.Errorf("runtime.PopulateQueryParameters(msg, %v, _) failed with %q; want error %q", spec.values, err, spec.wanterr)
				}
				return
			}
			if err != nil {
				t.Errorf("runtime.PopulateQueryParameters(msg, %v, _) failed with %v; want success", spec.values, err)
				return
			}
			if diff := cmp.Diff(spec.want, msg, protocmp.Transform()); diff != "" {
				t.Errorf("runtime.PopulateQueryParameters(msg, %v, _): %s", spec.values, diff)
			}
		})
	}
}

func TestPopulateParametersWithFilters(t *testing.T) {
	for _, spec := range []struct {
		values url.Values
		filter *utilities.DoubleArray
		want   proto.Message
	}{
		{
			values: url.Values{
				"bool_value":     {"true"},
				"string_value":   {"str"},
				"repeated_value": {"a", "b", "c"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"bool_value"}, {"repeated_value"},
			}),
			want: &examplepb.Proto3Message{
				StringValue: "str",
			},
		},
		{
			values: url.Values{
				"nested.nested.bool_value":   {"true"},
				"nested.nested.string_value": {"str"},
				"nested.string_value":        {"str"},
				"string_value":               {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"nested"},
			}),
			want: &examplepb.Proto3Message{
				StringValue: "str",
			},
		},
		{
			values: url.Values{
				"nested.nested.bool_value":   {"true"},
				"nested.nested.string_value": {"str"},
				"nested.string_value":        {"str"},
				"string_value":               {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"nested", "nested"},
			}),
			want: &examplepb.Proto3Message{
				Nested: &examplepb.Proto3Message{
					StringValue: "str",
				},
				StringValue: "str",
			},
		},
		{
			values: url.Values{
				"nested.nested.bool_value":   {"true"},
				"nested.nested.string_value": {"str"},
				"nested.string_value":        {"str"},
				"string_value":               {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"nested", "nested", "string_value"},
			}),
			want: &examplepb.Proto3Message{
				Nested: &examplepb.Proto3Message{
					StringValue: "str",
					Nested: &examplepb.Proto3Message{
						BoolValue: true,
					},
				},
				StringValue: "str",
			},
		},
		{
			values: url.Values{
				"nested.bool_value":   {"true"},
				"nested.string_value": {"str"},
				"bool_value":          {"true"},
				"string_value":        {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"nested", "bool_value"}, {"nested", "string_value"}, {"bool_value"},
			}),
			want: &examplepb.Proto3Message{
				StringValue: "str",
			},
		},
		{
			values: url.Values{
				"nested.nested.string_value": {"str"},
				"nested.string_value":        {"str"},
				"string_value":               {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"nested", "nested", "string_value"}, {"nested", "string_value"},
			}),
			want: &examplepb.Proto3Message{
				StringValue: "str",
			},
		},
		{
			// Setting the parent of a filtered field would replace the value
			// bound from the path, e.g. {timestamp_value.seconds}.
			values: url.Values{
				"timestamp_value": {"2001-01-01T00:00:00Z"},
				"string_value":    {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"timestamp_value", "seconds"},
			}),
			want: &examplepb.Proto3Message{
				StringValue: "str",
			},
		},
		{
			values: url.Values{
				"timestampValue": {"2001-01-01T00:00:00Z"},
				"string_value":   {"str"},
			},
			filter: utilities.NewDoubleArray([][]string{
				{"timestamp_value", "seconds"},
			}),
			want: &examplepb.Proto3Message{
				StringValue: "str",
			},
		},
	} {
		msg := spec.want.ProtoReflect().New().Interface()
		err := runtime.PopulateQueryParameters(msg, spec.values, spec.filter)
		if err != nil {
			t.Errorf("runtime.PoplateQueryParameters(msg, %v, %v) failed with %v; want success", spec.values, spec.filter, err)
			continue
		}
		if got, want := msg, spec.want; !proto.Equal(got, want) {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v = %v; want %v", spec.values, spec.filter, got, want)
		}
	}
}

func TestPopulateQueryParametersWithInvalidNestedParameters(t *testing.T) {
	for _, spec := range []struct {
		msg    proto.Message
		values url.Values
		filter *utilities.DoubleArray
	}{
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"float_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"double_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"int64_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"int32_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"uint64_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"uint32_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"bool_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"string_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"repeated_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"enum_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"enum_value.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
		{
			msg: &examplepb.Proto3Message{},
			values: url.Values{
				"repeated_enum.nested": {"test"},
			},
			filter: utilities.NewDoubleArray(nil),
		},
	} {
		spec.msg = spec.msg.ProtoReflect().New().Interface()
		err := runtime.PopulateQueryParameters(spec.msg, spec.values, spec.filter)
		if err == nil {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v) did not fail; want error", spec.values, spec.filter)
		}
	}
}

func TestPopulateQueryParametersRejectsInvalidUTF8(t *testing.T) {
	// protojson refuses invalid UTF-8 in a string field of a request body.
	// The same value in a query parameter used to be stored as-is, so a
	// client could put bytes in a proto3 string that the body parser rejects.
	invalid := "adm\xffin"
	for _, spec := range []struct {
		name   string
		msg    proto.Message
		values url.Values
	}{
		{
			name:   "string field",
			msg:    &examplepb.Proto3Message{},
			values: url.Values{"string_value": {invalid}},
		},
		{
			name:   "repeated string field",
			msg:    &examplepb.Proto3Message{},
			values: url.Values{"repeated_value": {"ok", invalid}},
		},
		{
			name:   "string map key",
			msg:    &examplepb.Proto3Message{},
			values: url.Values{"map_value[" + invalid + "]": {"v"}},
		},
		{
			name:   "string map value",
			msg:    &examplepb.Proto3Message{},
			values: url.Values{"map_value[k]": {invalid}},
		},
		{
			name:   "StringValue wrapper",
			msg:    &examplepb.Proto3Message{},
			values: url.Values{"wrapper_string_value": {invalid}},
		},
	} {
		t.Run(spec.name, func(t *testing.T) {
			err := runtime.PopulateQueryParameters(spec.msg, spec.values, utilities.NewDoubleArray(nil))
			if err == nil {
				t.Errorf("PopulateQueryParameters(%v) succeeded; want an error", spec.values)
			}
		})
	}

	msg := &examplepb.Proto3Message{}
	if err := runtime.PopulateQueryParameters(msg, url.Values{"string_value": {"admin"}}, utilities.NewDoubleArray(nil)); err != nil {
		t.Fatalf("PopulateQueryParameters(valid string) failed: %v", err)
	}
	if got, want := msg.GetStringValue(), "admin"; got != want {
		t.Errorf("string_value = %q, want %q", got, want)
	}
}

func TestPopulateQueryParametersWithDuplicateFieldNames(t *testing.T) {
	// A field is addressable by both its proto name and its JSON name, so a
	// request that spells one field both ways sets it twice. protojson refuses
	// that in a body ("duplicate field"), and here the value that survived
	// depended on map iteration order, so the query parser refuses it too.
	for _, spec := range []struct {
		values  url.Values
		wantErr string
	}{
		{
			values:  url.Values{"string_value": {"a"}, "stringValue": {"b"}},
			wantErr: `duplicate field "string_value"`,
		},
		{
			values:  url.Values{"repeated_value": {"a"}, "repeatedValue": {"b"}},
			wantErr: `duplicate field "repeated_value"`,
		},
		{
			values:  url.Values{"nested.string_value": {"a"}, "nested.stringValue": {"b"}},
			wantErr: `duplicate field "nested.string_value"`,
		},
		{
			values:  url.Values{"map_value[key]": {"a"}, "mapValue[key]": {"b"}},
			wantErr: `duplicate field "map_value[key]"`,
		},
	} {
		msg := &examplepb.Proto3Message{}
		err := runtime.PopulateQueryParameters(msg, spec.values, utilities.NewDoubleArray(nil))
		if err == nil || err.Error() != spec.wantErr {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, nil) = %v; want %v", spec.values, err, spec.wantErr)
		}
	}

	// Separate keys of one map, keys naming different fields, and a field the
	// filter drops under either name are not duplicates.
	for _, spec := range []struct {
		values url.Values
		filter *utilities.DoubleArray
		want   proto.Message
	}{
		{
			values: url.Values{"map_value[one]": {"a"}, "mapValue[two]": {"b"}},
			filter: utilities.NewDoubleArray(nil),
			want: &examplepb.Proto3Message{
				MapValue: map[string]string{"one": "a", "two": "b"},
			},
		},
		{
			values: url.Values{"string_value": {"a"}, "stringValue": {"b"}, "bool_value": {"true"}},
			filter: utilities.NewDoubleArray([][]string{{"string_value"}}),
			want: &examplepb.Proto3Message{
				BoolValue: true,
			},
		},
		{
			values: url.Values{"not_a_field": {"a"}, "notAField": {"b"}},
			filter: utilities.NewDoubleArray(nil),
			want:   &examplepb.Proto3Message{},
		},
	} {
		msg := &examplepb.Proto3Message{}
		if err := runtime.PopulateQueryParameters(msg, spec.values, spec.filter); err != nil {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v) failed with %v; want success", spec.values, spec.filter, err)
			continue
		}
		if diff := cmp.Diff(spec.want, msg, protocmp.Transform()); diff != "" {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v): %s", spec.values, spec.filter, diff)
		}
	}
}

func TestPopulateQueryParametersWithDuplicateMapKeys(t *testing.T) {
	// One map entry can be named by several query keys, either through the two
	// map syntaxes or through key spellings that parse to the same value. The
	// value that survived used to depend on map iteration order.
	for _, spec := range []struct {
		values  url.Values
		wantErr string
	}{
		{
			values:  url.Values{"map_value[key]": {"a"}, "map_value": {"key", "b"}},
			wantErr: `duplicate key "key" in map "grpc.gateway.runtime.internal.examplepb.Proto3Message.map_value"`,
		},
		{
			values:  url.Values{"map_value[key]": {"a"}, "mapValue": {"key", "b"}},
			wantErr: `duplicate key "key" in map "grpc.gateway.runtime.internal.examplepb.Proto3Message.map_value"`,
		},
		{
			values:  url.Values{"map_value3[1]": {"a"}, "map_value3[01]": {"b"}},
			wantErr: `duplicate key "1" in map "grpc.gateway.runtime.internal.examplepb.Proto3Message.map_value3"`,
		},
		{
			values:  url.Values{"map_value15[true]": {"a"}, "map_value15[1]": {"b"}},
			wantErr: `duplicate key "true" in map "grpc.gateway.runtime.internal.examplepb.Proto3Message.map_value15"`,
		},
	} {
		msg := &examplepb.Proto3Message{}
		err := runtime.PopulateQueryParameters(msg, spec.values, utilities.NewDoubleArray(nil))
		if err == nil || err.Error() != spec.wantErr {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, nil) = %v; want %v", spec.values, err, spec.wantErr)
		}
	}
}

func TestPopulateQueryParametersWithUnknownNestedField(t *testing.T) {
	for _, spec := range []struct {
		values url.Values
		filter *utilities.DoubleArray
		want   proto.Message
	}{
		{
			values: url.Values{"unrelated.unknown": {"x"}},
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nested.unknown": {"x"}},
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nested_oneof_value_one.unknown": {"x"}},
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nestedOneofValueOne.unknown": {"x"}},
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nested.nestedOneofValueOne.unknown[key]": {"x"}},
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nested_oneof_value_one.unknown": {"a"}, "nestedOneofValueOne.unknown": {"b"}},
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nestedOneofValueOne.unknown": {"x"}, "nested_oneof_int32_value": {"1"}},
			want: &examplepb.Proto3Message{
				NestedOneofValue: &examplepb.Proto3Message_NestedOneofInt32Value{NestedOneofInt32Value: 1},
			},
		},
		{
			values: url.Values{"nestedOneofValueOne.unknown": {"x"}},
			filter: utilities.NewDoubleArray([][]string{{"nested_oneof_value_one"}}),
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"stringValue.unknown": {"x"}},
			filter: utilities.NewDoubleArray([][]string{{"string_value"}}),
			want:   &examplepb.Proto3Message{},
		},
		{
			values: url.Values{"nestedOneofValueOne.stringValue": {"x"}},
			want: &examplepb.Proto3Message{
				NestedOneofValue: &examplepb.Proto3Message_NestedOneofValueOne{
					NestedOneofValueOne: &examplepb.Proto3Message{StringValue: "x"},
				},
			},
		},
	} {
		if spec.filter == nil {
			spec.filter = utilities.NewDoubleArray(nil)
		}
		msg := &examplepb.Proto3Message{}
		if err := runtime.PopulateQueryParameters(msg, spec.values, spec.filter); err != nil {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v) failed with %v; want success", spec.values, spec.filter, err)
			continue
		}
		if diff := cmp.Diff(spec.want, msg, protocmp.Transform()); diff != "" {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, %v): %s", spec.values, spec.filter, diff)
		}
	}

	for _, values := range []url.Values{
		{"stringValue.unknown": {"x"}},
		{"nested.stringValue.unknown": {"x"}},
	} {
		msg := &examplepb.Proto3Message{}
		if err := runtime.PopulateQueryParameters(msg, values, utilities.NewDoubleArray(nil)); err == nil {
			t.Errorf("runtime.PopulateQueryParameters(msg, %v, nil) did not fail; want error", values)
		}
	}
}

func TestPopulateQueryParametersWithDeeplyNestedField(t *testing.T) {
	const maxDepth = 10000
	for _, spec := range []struct {
		depth   int
		wantErr bool
	}{
		{depth: 1},
		{depth: maxDepth},
		{depth: maxDepth + 1, wantErr: true},
		{depth: 100000, wantErr: true},
	} {
		msg := &examplepb.Proto3Message{}
		key := strings.Repeat("nested.", spec.depth) + "string_value"
		err := runtime.PopulateQueryParameters(msg, url.Values{key: {"x"}}, utilities.NewDoubleArray(nil))
		if spec.wantErr {
			if err == nil {
				t.Errorf("runtime.PopulateQueryParameters(msg, %d nested levels, nil) = nil; want error", spec.depth)
				continue
			}
			if len(err.Error()) > 200 {
				t.Errorf("runtime.PopulateQueryParameters(msg, %d nested levels, nil) returned an error of %d bytes; want the key left out of it", spec.depth, len(err.Error()))
			}
			continue
		}
		if err != nil {
			t.Errorf("runtime.PopulateQueryParameters(msg, %d nested levels, nil) = %v; want nil", spec.depth, err)
			continue
		}
		depth := 0
		for m := msg; m.GetNested() != nil; m = m.GetNested() {
			depth++
		}
		if depth != spec.depth {
			t.Errorf("runtime.PopulateQueryParameters(msg, %d nested levels, nil) built %d nested levels", spec.depth, depth)
		}
	}
}

func TestPopulateFieldFromPathWithDeeplyNestedField(t *testing.T) {
	msg := &examplepb.Proto3Message{}
	path := strings.Repeat("nested.", 10001) + "string_value"
	if err := runtime.PopulateFieldFromPath(msg, path, "x"); err == nil {
		t.Errorf("runtime.PopulateFieldFromPath(msg, 10001 nested levels, \"x\") = nil; want error")
	}
}
