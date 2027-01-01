package runtime_test

import (
	"bytes"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestJSONPbMarshal(t *testing.T) {
	msg := examplepb.ABitOfEverything{
		SingleNested:        &examplepb.ABitOfEverything_Nested{},
		RepeatedStringValue: []string{},
		MappedStringValue:   map[string]string{},
		MappedNestedValue:   map[string]*examplepb.ABitOfEverything_Nested{},
		RepeatedEnumValue:   []examplepb.NumericEnum{},
		TimestampValue:      &timestamppb.Timestamp{},
		Uuid:                "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
		Nested: []*examplepb.ABitOfEverything_Nested{
			{
				Name:   "foo",
				Amount: 12345,
			},
		},
		Uint64Value: 0xFFFFFFFFFFFFFFFF,
		EnumValue:   examplepb.NumericEnum_ONE,
		OneofValue: &examplepb.ABitOfEverything_OneofString{
			OneofString: "bar",
		},
		MapValue: map[string]examplepb.NumericEnum{
			"a": examplepb.NumericEnum_ONE,
			"b": examplepb.NumericEnum_ZERO,
		},
		RepeatedEnumAnnotation:   []examplepb.NumericEnum{},
		EnumValueAnnotation:      examplepb.NumericEnum_ONE,
		RepeatedStringAnnotation: []string{},
		RepeatedNestedAnnotation: []*examplepb.ABitOfEverything_Nested{},
		NestedAnnotation:         &examplepb.ABitOfEverything_Nested{},
	}

	for i, spec := range []struct {
		useEnumNumbers, emitUnpopulated bool
		indent                          string
		useProtoNames                   bool
		verifier                        func(json string)
	}{
		{
			verifier: func(json string) {
				if !strings.Contains(json, "ONE") {
					t.Errorf(`strings.Contains(%q, "ONE") = false; want true`, json)
				}
				if want := "uint64Value"; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
		{
			useEnumNumbers: true,
			verifier: func(json string) {
				if strings.Contains(json, "ONE") {
					t.Errorf(`strings.Contains(%q, "ONE") = true; want false`, json)
				}
			},
		},
		{
			emitUnpopulated: true,
			verifier: func(json string) {
				if want := `"sfixed32Value"`; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
		{
			indent: "\t\t",
			verifier: func(json string) {
				if want := "\t\t\"amount\":"; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
		{
			useProtoNames: true,
			verifier: func(json string) {
				if want := "uint64_value"; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			m := runtime.JSONPb{
				MarshalOptions: protojson.MarshalOptions{
					EmitUnpopulated: spec.emitUnpopulated,
					Indent:          spec.indent,
					UseProtoNames:   spec.useProtoNames,
					UseEnumNumbers:  spec.useEnumNumbers,
				},
			}
			buf, err := m.Marshal(&msg)
			if err != nil {
				t.Errorf("m.Marshal(%v) failed with %v; want success; spec=%v", &msg, err, spec)
			}

			var got examplepb.ABitOfEverything
			unmarshaler := &protojson.UnmarshalOptions{}
			if err = unmarshaler.Unmarshal(buf, &got); err != nil {
				t.Errorf("jsonpb.UnmarshalString(%q, &got) failed with %v; want success; spec=%v", string(buf), err, spec)
			}
			if diff := cmp.Diff(&got, &msg, protocmp.Transform()); diff != "" {
				t.Errorf("case %d: spec=%v; %s", i, spec, diff)
			}
			if spec.verifier != nil {
				spec.verifier(string(buf))
			}
		})
	}
}

func TestJSONPbMarshalStringNonProto(t *testing.T) {
	var m runtime.JSONPb
	const invalid = "a\xffb"
	for _, value := range []any{
		invalid,
		proto.String(invalid),
		[]string{"ok", invalid},
		map[string]string{"key": invalid},
		map[string]string{invalid: "one", "a�b": "two"},
	} {
		if got, err := m.Marshal(value); err == nil {
			t.Errorf("Marshal(%T) = %s, want an error", value, got)
		}
	}

	// A literal replacement character is valid UTF-8.
	if got, err := m.Marshal([]string{"é", "a�b"}); err != nil || string(got) != `["é","a�b"]` {
		t.Errorf("Marshal(valid strings) = %s, %v", got, err)
	}
}

func TestJSONPbMarshalFields(t *testing.T) {
	var m runtime.JSONPb
	m.UseEnumNumbers = true // builtin fixtures include an enum, expected to be marshaled as int

	for _, spec := range builtinFieldFixtures {
		m.Indent = spec.indent

		buf, err := m.Marshal(spec.data)
		if err != nil {
			t.Errorf("m.Marshal(%#v) failed with %v; want success", spec.data, err)
		}

		if got, want := string(buf), spec.json; got != want {
			t.Errorf("m.Marshal(%#v) = %q; want %q", spec.data, got, want)
		}
	}

	// Reset m.Indent to ensure no unintended indentation settings carry over to subsequent tests
	m.Indent = ""

	nums := []examplepb.NumericEnum{examplepb.NumericEnum_ZERO, examplepb.NumericEnum_ONE}

	buf, err := m.Marshal(nums)
	if err != nil {
		t.Errorf("m.Marshal(%#v) failed with %v; want success", nums, err)
	}
	if got, want := string(buf), `[0,1]`; got != want {
		t.Errorf("m.Marshal(%#v) = %q; want %q", nums, got, want)
	}

	m.UseEnumNumbers = false
	buf, err = m.Marshal(examplepb.NumericEnum_ONE)
	if err != nil {
		t.Errorf("m.Marshal(%#v) failed with %v; want success", examplepb.NumericEnum_ONE, err)
	}
	if got, want := string(buf), `"ONE"`; got != want {
		t.Errorf("m.Marshal(%#v) = %q; want %q", examplepb.NumericEnum_ONE, got, want)
	}

	buf, err = m.Marshal(nums)
	if err != nil {
		t.Errorf("m.Marshal(%#v) failed with %v; want success", nums, err)
	}
	if got, want := string(buf), `["ZERO","ONE"]`; got != want {
		t.Errorf("m.Marshal(%#v) = %q; want %q", nums, got, want)
	}
}

func TestJSONPbMarshalNonFiniteFloatNonProto(t *testing.T) {
	// A response_body naming a float or double field is marshaled by
	// marshalNonProtoField rather than protojson. encoding/json cannot
	// represent NaN or infinities, so they must be written the way protojson
	// writes them instead of failing the whole response.
	inf := math.Inf(1)
	for _, spec := range []struct {
		data interface{}
		want string
	}{
		{data: math.NaN(), want: `"NaN"`},
		{data: math.Inf(1), want: `"Infinity"`},
		{data: math.Inf(-1), want: `"-Infinity"`},
		{data: float32(math.Inf(1)), want: `"Infinity"`},
		{data: &inf, want: `"Infinity"`},
		{data: 1.5, want: `1.5`},
		{data: []float64{1.5, math.NaN(), math.Inf(-1)}, want: `[1.5,"NaN","-Infinity"]`},
		{data: []float32{float32(math.Inf(1))}, want: `["Infinity"]`},
		{data: map[string]float64{"a": math.NaN()}, want: `{"a":"NaN"}`},
	} {
		var m runtime.JSONPb
		buf, err := m.Marshal(spec.data)
		if err != nil {
			t.Errorf("m.Marshal(%v) failed with %v; want success", spec.data, err)
			continue
		}
		if got := string(buf); got != spec.want {
			t.Errorf("m.Marshal(%v) = %s; want %s", spec.data, got, spec.want)
		}
	}
}

func TestJSONPbMarshalBytesInCollections(t *testing.T) {
	for _, emit := range []bool{false, true} {
		m := runtime.JSONPb{MarshalOptions: protojson.MarshalOptions{EmitUnpopulated: emit}}
		list := [][]byte{nil, {}, {1}}
		fields := map[string][]byte{"a": nil, "b": {}, "c": {1}}
		for _, tc := range []struct {
			in   any
			want string
		}{
			{list, `["","","AQ=="]`},
			{fields, `{"a":"","b":"","c":"AQ=="}`},
			{map[int32][]byte{1: nil}, `{"1":""}`},
			{[]byte(nil), ""},
		} {
			got, err := m.Marshal(tc.in)
			if err != nil || string(got) != tc.want {
				t.Errorf("EmitUnpopulated=%v: Marshal(%#v) = %q, %v; want %q", emit, tc.in, got, err, tc.want)
			}
		}
		if list[0] != nil || fields["a"] != nil {
			t.Error("Marshal modified its input")
		}
	}
}

func TestJSONPbMarshalStreamBytes(t *testing.T) {
	// ForwardResponseStream wraps response_body in a result object.
	m := &runtime.JSONPb{}
	for _, tc := range []struct {
		body any
		want string
	}{
		{[]byte(nil), `{"result":null}`},
		{[][]byte{nil}, `{"result":[""]}`},
		{map[string][]byte{"a": nil}, `{"result":{"a":""}}`},
	} {
		got, err := m.Marshal(map[string]any{"result": tc.body})
		if err != nil || string(got) != tc.want {
			t.Errorf("Marshal stream chunk (%T) = %q, %v; want %q", tc.body, got, err, tc.want)
		}
	}
}

func TestJSONPbMarshalNilBytes(t *testing.T) {
	// A response_body naming an unset bytes field hands marshalNonProtoField a
	// nil []byte. It must be written neither as an empty list (with
	// EmitUnpopulated) nor as null: nothing is written instead, also with Indent.
	for _, opts := range []protojson.MarshalOptions{
		{}, {EmitUnpopulated: true}, {Indent: "  "}, {EmitUnpopulated: true, Indent: "  "},
	} {
		m := runtime.JSONPb{MarshalOptions: opts}
		wantList := `null`
		if opts.EmitUnpopulated {
			wantList = `[]`
		}
		for _, spec := range []struct {
			data interface{}
			want string
		}{
			{data: ([]byte)(nil), want: ``},
			{data: ([]string)(nil), want: wantList},
		} {
			buf, err := m.Marshal(spec.data)
			if err != nil {
				t.Errorf("EmitUnpopulated=%v Indent=%q: m.Marshal(%#v) failed with %v; want success", opts.EmitUnpopulated, opts.Indent, spec.data, err)
				continue
			}
			if got := string(buf); got != spec.want {
				t.Errorf("EmitUnpopulated=%v Indent=%q: m.Marshal(%#v) = %q; want %q", opts.EmitUnpopulated, opts.Indent, spec.data, got, spec.want)
			}
		}
	}
}

func TestJSONPbUnmarshal(t *testing.T) {
	var (
		m   runtime.JSONPb
		got examplepb.ABitOfEverything
	)
	for i, data := range []string{
		`{
			"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			"nested": [
				{"name": "foo", "amount": 12345}
			],
			"uint64Value": 18446744073709551615,
			"enumValue": "ONE",
			"oneofString": "bar",
			"mapValue": {
				"a": 1,
				"b": 0
			}
		}`,
		`{
			"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			"nested": [
				{"name": "foo", "amount": 12345}
			],
			"uint64Value": "18446744073709551615",
			"enumValue": "ONE",
			"oneofString": "bar",
			"mapValue": {
				"a": 1,
				"b": 0
			}
		}`,
		`{
			"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			"nested": [
				{"name": "foo", "amount": 12345}
			],
			"uint64Value": 18446744073709551615,
			"enumValue": 1,
			"oneofString": "bar",
			"mapValue": {
				"a": 1,
				"b": 0
			}
		}`,
	} {
		if err := m.Unmarshal([]byte(data), &got); err != nil {
			t.Errorf("case %d: m.Unmarshal(%q, &got) failed with %v; want success", i, data, err)
		}

		want := examplepb.ABitOfEverything{
			Uuid: "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			Nested: []*examplepb.ABitOfEverything_Nested{
				{
					Name:   "foo",
					Amount: 12345,
				},
			},
			Uint64Value: 0xFFFFFFFFFFFFFFFF,
			EnumValue:   examplepb.NumericEnum_ONE,
			OneofValue: &examplepb.ABitOfEverything_OneofString{
				OneofString: "bar",
			},
			MapValue: map[string]examplepb.NumericEnum{
				"a": examplepb.NumericEnum_ONE,
				"b": examplepb.NumericEnum_ZERO,
			},
		}

		if diff := cmp.Diff(&got, &want, protocmp.Transform()); diff != "" {
			t.Errorf("case %d: %s", i, diff)
		}
	}
}

func TestJSONPbUnmarshalEnumNonProto(t *testing.T) {
	// A body bound directly to an enum (or repeated enum) field decodes through
	// decodeNonProtoField rather than protojson. Numeric values there must be
	// validated the same way protojson validates them: integral and within
	// int32 range, otherwise they get silently truncated/wrapped into a bogus
	// enum value.
	var m runtime.JSONPb

	for _, data := range []string{"4294967297", "-4294967297", "1.9", "1.0000000000000001", "1e-400"} {
		var got examplepb.NumericEnum
		if err := m.Unmarshal([]byte(data), &got); err == nil {
			t.Errorf("m.Unmarshal(%q, enum) = %d; want error", data, int32(got))
		}
	}

	var gotSlice []examplepb.NumericEnum
	if err := m.Unmarshal([]byte(`[4294967297]`), &gotSlice); err == nil {
		t.Errorf("m.Unmarshal([4294967297], []enum) = %v; want error", gotSlice)
	}

	for _, data := range []string{"1", "1.0", "10e-1"} {
		var valid examplepb.NumericEnum
		if err := m.Unmarshal([]byte(data), &valid); err != nil {
			t.Errorf("m.Unmarshal(%q, enum) failed with %v; want success", data, err)
		} else if valid != examplepb.NumericEnum_ONE {
			t.Errorf("m.Unmarshal(%q, enum) = %d; want %d", data, int32(valid), int32(examplepb.NumericEnum_ONE))
		}
	}
}

func TestJSONPbUnmarshalScalarNonProto(t *testing.T) {
	// A body bound directly to a numeric or bytes field decodes through
	// decodeNonProtoField rather than protojson. It must accept the forms
	// protojson accepts for the same field, such as int64 values written as
	// strings, which is how protojson itself writes them.
	var m runtime.JSONPb

	for _, spec := range []struct {
		json string
		dest interface{}
		want interface{}
	}{
		{json: `"123"`, dest: new(int64), want: int64(123)},
		{json: `"-5"`, dest: new(int32), want: int32(-5)},
		{json: `"18446744073709551615"`, dest: new(uint64), want: uint64(18446744073709551615)},
		{json: `"7"`, dest: new(uint32), want: uint32(7)},
		{json: `"1.5"`, dest: new(float32), want: float32(1.5)},
		{json: `"Infinity"`, dest: new(float64), want: math.Inf(1)},
		{json: `"_-8"`, dest: new([]byte), want: []byte{0xff, 0xef}},
		{json: `["1","2"]`, dest: new([]int64), want: []int64{1, 2}},
		{json: `{"a":"5"}`, dest: new(map[string]int64), want: map[string]int64{"a": 5}},
		{json: `"123"`, dest: new(*int64), want: proto.Int64(123)},
	} {
		if err := m.Unmarshal([]byte(spec.json), spec.dest); err != nil {
			t.Errorf("m.Unmarshal(%s, %T) failed with %v; want success", spec.json, spec.dest, err)
			continue
		}
		if diff := cmp.Diff(reflect.ValueOf(spec.dest).Elem().Interface(), spec.want); diff != "" {
			t.Errorf("m.Unmarshal(%s, %T): %s", spec.json, spec.dest, diff)
		}
	}

	var nan float64
	if err := m.Unmarshal([]byte(`"NaN"`), &nan); err != nil || !math.IsNaN(nan) {
		t.Errorf("m.Unmarshal(\"NaN\", float64) = %v, %v; want NaN", nan, err)
	}

	for _, spec := range []struct {
		json string
		dest interface{}
	}{
		{json: `"2147483648"`, dest: new(int32)},
		{json: `"-1"`, dest: new(uint64)},
		{json: `"abc"`, dest: new(int64)},
		{json: `1.5`, dest: new(int64)},
	} {
		if err := m.Unmarshal([]byte(spec.json), spec.dest); err == nil {
			t.Errorf("m.Unmarshal(%s, %T) succeeded; want an error", spec.json, spec.dest)
		}
	}

	opt := proto.Int64(1)
	if err := m.Unmarshal([]byte("null"), &opt); err != nil || opt != nil {
		t.Errorf("m.Unmarshal(null, *int64) = %v, %v; want nil", opt, err)
	}
}

func TestJSONPbRejectsNullScalarItems(t *testing.T) {
	var m runtime.JSONPb
	for _, tc := range []struct {
		input string
		dest  any
	}{
		{`[3, null]`, new([]int32)},
		{`[null]`, new([]bool)},
		{`[null]`, new([][]byte)},
		{`{"k": null}`, new(map[string]string)},
		{`{"k": null}`, new(map[string]float64)},
		{`{"k": null}`, new(map[string][]byte)},
	} {
		if err := m.NewDecoder(strings.NewReader(tc.input)).Decode(tc.dest); err == nil {
			t.Errorf("Decode(%s) into %T succeeded, want an error", tc.input, tc.dest)
		}
		// A null for the entire field is still valid.
		if err := m.Unmarshal([]byte("null"), tc.dest); err != nil {
			t.Errorf("Unmarshal(null) into %T: %v", tc.dest, err)
		}
	}

	// A google.protobuf.Value can represent a JSON null.
	var values map[string]*structpb.Value
	if err := m.Unmarshal([]byte(`{"k":null}`), &values); err != nil || !proto.Equal(values["k"], structpb.NewNullValue()) {
		t.Errorf("Unmarshal null Value = %v, %v", values, err)
	}
}

func TestJSONPbUnmarshalMapDuplicateKeyNonProto(t *testing.T) {
	// A body bound directly to a map field decodes through decodeNonProtoField
	// rather than protojson. A repeated key there must be rejected the way
	// protojson rejects it, instead of one of the values being kept silently.
	var m runtime.JSONPb

	var gotStrings map[string]string
	if err := m.Unmarshal([]byte(`{"a":"x","a":"y"}`), &gotStrings); err == nil {
		t.Errorf("m.Unmarshal(duplicate key, map[string]string) = %v; want error", gotStrings)
	}

	var gotInts map[int32]string
	if err := m.Unmarshal([]byte(`{"1":"x","01":"y"}`), &gotInts); err == nil || !strings.Contains(err.Error(), "duplicate map key") {
		t.Errorf("m.Unmarshal(duplicate key, map[int32]string) = %v, %v; want duplicate map key error", gotInts, err)
	}

	var valid map[int32]string
	if err := m.Unmarshal([]byte(`{"1":"x","2":"y"}`), &valid); err != nil {
		t.Errorf("m.Unmarshal(distinct keys, map[int32]string) failed with %v; want success", err)
	} else if len(valid) != 2 || valid[1] != "x" || valid[2] != "y" {
		t.Errorf("m.Unmarshal(distinct keys, map[int32]string) = %v; want map[1:x 2:y]", valid)
	}
}

func TestJSONPbUnmarshalMapIntegerKeysNonProto(t *testing.T) {
	// The same keys as protojson accepts for a map field inside a message.
	var m runtime.JSONPb
	for _, spec := range []struct {
		input string
		want  any // a nil map means an error
	}{
		{`{"01":"a","+2":"b","-03":"c","-0":"d"}`, map[int32]string{1: "a", 2: "b", -3: "c", 0: "d"}},
		{`{"01":"a","+2":"b","-03":"c","-0":"d"}`, map[int64]string{1: "a", 2: "b", -3: "c", 0: "d"}},
		{`{"010":"a","00":"b"}`, map[uint32]string{10: "a", 0: "b"}},
		{`{"010":"a","00":"b"}`, map[uint64]string{10: "a", 0: "b"}},
		{`{"1e2":"a"}`, map[int32]string(nil)},
		{`{"5.0":"a"}`, map[int64]string(nil)},
		{`{"2147483648":"a"}`, map[int32]string(nil)},
		{`{"1e2":"a"}`, map[uint32]string(nil)},
		{`{"-0":"a"}`, map[uint32]string(nil)},
		{`{"-0":"a"}`, map[uint64]string(nil)},
	} {
		got := reflect.New(reflect.TypeOf(spec.want))
		err := m.Unmarshal([]byte(spec.input), got.Interface())
		if reflect.ValueOf(spec.want).IsNil() {
			if err == nil {
				t.Errorf("m.Unmarshal(%s, %T) = %v; want error", spec.input, spec.want, got.Elem())
			}
			continue
		}
		if err != nil {
			t.Errorf("m.Unmarshal(%s, %T) failed with %v; want success", spec.input, spec.want, err)
		} else if !reflect.DeepEqual(got.Elem().Interface(), spec.want) {
			t.Errorf("m.Unmarshal(%s, %T) = %v; want %v", spec.input, spec.want, got.Elem(), spec.want)
		}
	}
}

func TestJSONPbUnmarshalStringNonProto(t *testing.T) {
	// A body bound directly to a string field decodes through
	// decodeNonProtoField rather than protojson. encoding/json replaces
	// invalid UTF-8 and unpaired surrogates with U+FFFD, while protojson
	// rejects them for the same field in a message, so reject them here too.
	var m runtime.JSONPb

	for _, spec := range []struct {
		json string
		dest interface{}
	}{
		{json: "\"a\xffb\"", dest: new(string)},
		{json: `"a\ud800b"`, dest: new(string)},
		{json: `"a\udc00b"`, dest: new(*string)},
		{json: "[\"ok\",\"a\xffb\"]", dest: new([]string)},
		{json: `{"k":"a\ud800b"}`, dest: new(map[string]string)},
		{json: "{\"a\xffb\":\"v\"}", dest: new(map[string]string)},
		{json: `{"a\ud800b":"v"}`, dest: new(map[string]string)},
	} {
		if err := m.Unmarshal([]byte(spec.json), spec.dest); err == nil {
			t.Errorf("m.Unmarshal(%q, %T) = %q; want an error", spec.json, spec.dest, reflect.ValueOf(spec.dest).Elem().Interface())
		}
	}

	for _, spec := range []struct {
		json string
		dest interface{}
		want interface{}
	}{
		{json: `"aé😀�"`, dest: new(string), want: "aé\U0001f600�"},
		{json: `"x"`, dest: new(*string), want: proto.String("x")},
		{json: `["a","b"]`, dest: new([]string), want: []string{"a", "b"}},
		{json: ` { "k" : "v", "é" : "w" } `, dest: new(map[string]string), want: map[string]string{"k": "v", "é": "w"}},
	} {
		if err := m.Unmarshal([]byte(spec.json), spec.dest); err != nil {
			t.Errorf("m.Unmarshal(%s, %T) failed with %v; want success", spec.json, spec.dest, err)
			continue
		}
		if diff := cmp.Diff(reflect.ValueOf(spec.dest).Elem().Interface(), spec.want); diff != "" {
			t.Errorf("m.Unmarshal(%s, %T): %s", spec.json, spec.dest, diff)
		}
	}
}

func TestJSONPbUnmarshalFields(t *testing.T) {
	var m runtime.JSONPb
	for _, fixt := range fieldFixtures {
		if fixt.skipUnmarshal {
			continue
		}

		dest := reflect.New(reflect.TypeOf(fixt.data))
		if err := m.Unmarshal([]byte(fixt.json), dest.Interface()); err != nil {
			t.Errorf("m.Unmarshal(%q, %T) failed with %v; want success", fixt.json, dest.Interface(), err)
		}
		if diff := cmp.Diff(dest.Elem().Interface(), fixt.data, protocmp.Transform()); diff != "" {
			t.Errorf("dest = %#v; want %#v; input = %v", dest.Elem().Interface(), fixt.data, fixt.json)
		}
	}
}

func TestJSONPbEncoder(t *testing.T) {
	msg := examplepb.ABitOfEverything{
		SingleNested:        &examplepb.ABitOfEverything_Nested{},
		RepeatedStringValue: []string{},
		MappedStringValue:   map[string]string{},
		MappedNestedValue:   map[string]*examplepb.ABitOfEverything_Nested{},
		RepeatedEnumValue:   []examplepb.NumericEnum{},
		TimestampValue:      &timestamppb.Timestamp{},
		Uuid:                "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
		Nested: []*examplepb.ABitOfEverything_Nested{
			{
				Name:   "foo",
				Amount: 12345,
			},
		},
		Uint64Value: 0xFFFFFFFFFFFFFFFF,
		OneofValue: &examplepb.ABitOfEverything_OneofString{
			OneofString: "bar",
		},
		MapValue: map[string]examplepb.NumericEnum{
			"a": examplepb.NumericEnum_ONE,
			"b": examplepb.NumericEnum_ZERO,
		},
		RepeatedEnumAnnotation:   []examplepb.NumericEnum{},
		EnumValueAnnotation:      examplepb.NumericEnum_ONE,
		RepeatedStringAnnotation: []string{},
		RepeatedNestedAnnotation: []*examplepb.ABitOfEverything_Nested{},
		NestedAnnotation:         &examplepb.ABitOfEverything_Nested{},
	}

	for i, spec := range []struct {
		useEnumNumbers, emitUnpopulated bool
		indent                          string
		useProtoNames                   bool
		verifier                        func(json string)
	}{
		{
			verifier: func(json string) {
				if !strings.Contains(json, "ONE") {
					t.Errorf(`strings.Contains(%q, "ONE") = false; want true`, json)
				}
				if want := "uint64Value"; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
		{
			useEnumNumbers: true,
			verifier: func(json string) {
				if strings.Contains(json, "ONE") {
					t.Errorf(`strings.Contains(%q, "ONE") = true; want false`, json)
				}
			},
		},
		{
			emitUnpopulated: true,
			verifier: func(json string) {
				if want := `"sfixed32Value"`; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
		{
			indent: "\t\t",
			verifier: func(json string) {
				if want := "\t\t\"amount\":"; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
		{
			useProtoNames: true,
			verifier: func(json string) {
				if want := "uint64_value"; !strings.Contains(json, want) {
					t.Errorf(`strings.Contains(%q, %q) = false; want true`, json, want)
				}
			},
		},
	} {
		m := runtime.JSONPb{
			MarshalOptions: protojson.MarshalOptions{
				EmitUnpopulated: spec.emitUnpopulated,
				Indent:          spec.indent,
				UseProtoNames:   spec.useProtoNames,
				UseEnumNumbers:  spec.useEnumNumbers,
			},
		}

		var buf bytes.Buffer
		enc := m.NewEncoder(&buf)
		if err := enc.Encode(&msg); err != nil {
			t.Errorf("enc.Encode(%v) failed with %v; want success; spec=%v", &msg, err, spec)
		}

		var got examplepb.ABitOfEverything
		unmarshaler := &protojson.UnmarshalOptions{}
		if err := unmarshaler.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Errorf("jsonpb.UnmarshalString(%q, &got) failed with %v; want success; spec=%v", buf.String(), err, spec)
		}
		if diff := cmp.Diff(&got, &msg, protocmp.Transform()); diff != "" {
			t.Errorf("case %d: %s", i, diff)
		}
		if spec.verifier != nil {
			spec.verifier(buf.String())
		}
	}
}

func TestJSONPbEncoderFields(t *testing.T) {
	var m runtime.JSONPb
	for _, fixt := range fieldFixtures {
		var buf bytes.Buffer
		enc := m.NewEncoder(&buf)
		if err := enc.Encode(fixt.data); err != nil {
			t.Errorf("enc.Encode(%#v) failed with %v; want success", fixt.data, err)
		}
		if got, want := buf.String(), fixt.json+string(m.Delimiter()); got != want {
			t.Errorf("enc.Encode(%#v) = %q; want %q", fixt.data, got, want)
		}
	}

	m.UseEnumNumbers = true
	buf, err := m.Marshal(examplepb.NumericEnum_ONE)
	if err != nil {
		t.Errorf("m.Marshal(%#v) failed with %v; want success", examplepb.NumericEnum_ONE, err)
	}
	if got, want := string(buf), "1"; got != want {
		t.Errorf("m.Marshal(%#v) = %q; want %q", examplepb.NumericEnum_ONE, got, want)
	}
}

func TestJSONPbDecoder(t *testing.T) {
	var (
		m   runtime.JSONPb
		got examplepb.ABitOfEverything
	)
	for _, data := range []string{
		`{
			"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			"nested": [
				{"name": "foo", "amount": 12345}
			],
			"uint64Value": 18446744073709551615,
			"enumValue": "ONE",
			"oneofString": "bar",
			"mapValue": {
				"a": 1,
				"b": 0
			}
		}`,
		`{
			"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			"nested": [
				{"name": "foo", "amount": 12345}
			],
			"uint64Value": "18446744073709551615",
			"enumValue": "ONE",
			"oneofString": "bar",
			"mapValue": {
				"a": 1,
				"b": 0
			}
		}`,
		`{
			"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			"nested": [
				{"name": "foo", "amount": 12345}
			],
			"uint64Value": 18446744073709551615,
			"enumValue": 1,
			"oneofString": "bar",
			"mapValue": {
				"a": 1,
				"b": 0
			}
		}`,
	} {
		r := strings.NewReader(data)
		dec := m.NewDecoder(r)
		if err := dec.Decode(&got); err != nil {
			t.Errorf("m.Unmarshal(&got) failed with %v; want success; data=%q", err, data)
		}

		want := examplepb.ABitOfEverything{
			Uuid: "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
			Nested: []*examplepb.ABitOfEverything_Nested{
				{
					Name:   "foo",
					Amount: 12345,
				},
			},
			Uint64Value: 0xFFFFFFFFFFFFFFFF,
			EnumValue:   examplepb.NumericEnum_ONE,
			OneofValue: &examplepb.ABitOfEverything_OneofString{
				OneofString: "bar",
			},
			MapValue: map[string]examplepb.NumericEnum{
				"a": examplepb.NumericEnum_ONE,
				"b": examplepb.NumericEnum_ZERO,
			},
		}
		if diff := cmp.Diff(&got, &want, protocmp.Transform()); diff != "" {
			t.Errorf("data %q: %s", data, diff)
		}
	}
}

func TestJSONPbDecoderFields(t *testing.T) {
	var m runtime.JSONPb
	for _, fixt := range fieldFixtures {
		if fixt.skipUnmarshal {
			continue
		}

		dest := reflect.New(reflect.TypeOf(fixt.data))
		dec := m.NewDecoder(strings.NewReader(fixt.json))
		if err := dec.Decode(dest.Interface()); err != nil {
			t.Errorf("dec.Decode(%T) failed with %v; want success; input = %q", dest.Interface(), err, fixt.json)
		}
		if got, want := dest.Elem().Interface(), fixt.data; !reflect.DeepEqual(got, want) {
			t.Errorf("dest = %#v; want %#v; input = %v", got, want, fixt.json)
		}
	}
}

func TestJSONPbDecoderUnknownField(t *testing.T) {
	var (
		m = runtime.JSONPb{
			UnmarshalOptions: protojson.UnmarshalOptions{
				DiscardUnknown: false,
			},
		}
		got examplepb.ABitOfEverything
	)
	data := `{
		"uuid": "6EC2446F-7E89-4127-B3E6-5C05E6BECBA7",
		"unknownField": "111"
	}`

	r := strings.NewReader(data)
	dec := m.NewDecoder(r)
	if err := dec.Decode(&got); err == nil {
		t.Errorf("m.Unmarshal(&got) not failed; want `unknown field` error; data=%q", data)
	}
}

var (
	fieldFixtures = []struct {
		data          interface{}
		json          string
		skipUnmarshal bool
	}{
		{data: int32(1), json: "1"},
		{data: proto.Int32(1), json: "1"},
		{data: int64(1), json: "1"},
		{data: proto.Int64(1), json: "1"},
		{data: uint32(1), json: "1"},
		{data: proto.Uint32(1), json: "1"},
		{data: uint64(1), json: "1"},
		{data: proto.Uint64(1), json: "1"},
		{data: "abc", json: `"abc"`},
		{data: []byte("abc"), json: `"YWJj"`},
		{data: []byte{}, json: `""`},
		{data: proto.String("abc"), json: `"abc"`},
		{data: float32(1.5), json: "1.5"},
		{data: proto.Float32(1.5), json: "1.5"},
		{data: float64(1.5), json: "1.5"},
		{data: proto.Float64(1.5), json: "1.5"},
		{data: true, json: "true"},
		{data: false, json: "false"},
		{data: (*string)(nil), json: "null"},
		{
			data: examplepb.NumericEnum_ONE,
			json: `"ONE"`,
		},
		{
			data: (*examplepb.NumericEnum)(proto.Int32(int32(examplepb.NumericEnum_ONE))),
			json: `"ONE"`,
		},
		// Like protojson, a value of an open enum that has no name is written
		// as its number.
		{
			data: examplepb.NumericEnum(5),
			json: `5`,
		},
		{
			data: []examplepb.NumericEnum{examplepb.NumericEnum_ONE, 5},
			json: `["ONE",5]`,
		},
		{
			data: map[string]examplepb.NumericEnum{"foo": 5},
			json: `{"foo":5}`,
		},

		{
			data: map[string]int32{
				"foo": 1,
			},
			json: `{"foo":1}`,
		},
		{
			data: map[string]*examplepb.SimpleMessage{
				"foo": {Id: "bar"},
			},
			json: `{"foo":{"id":"bar"}}`,
		},
		{
			data: map[int32]*examplepb.SimpleMessage{
				1: {Id: "foo"},
			},
			json: `{"1":{"id":"foo"}}`,
		},
		{
			data: map[bool]*examplepb.SimpleMessage{
				true: {Id: "foo"},
			},
			json: `{"true":{"id":"foo"}}`,
		},
		{
			data: &durationpb.Duration{
				Seconds: 123,
				Nanos:   456000000,
			},
			json: `"123.456s"`,
		},
		{
			data: &timestamppb.Timestamp{
				Seconds: 1462875553,
				Nanos:   123000000,
			},
			json: `"2016-05-10T10:19:13.123Z"`,
		},
		{
			data: new(emptypb.Empty),
			json: "{}",
		},
		{
			data: &structpb.Value{
				Kind: new(structpb.Value_NullValue),
			},
			json:          "null",
			skipUnmarshal: true,
		},
		{
			data: &structpb.Value{
				Kind: &structpb.Value_NumberValue{
					NumberValue: 123.4,
				},
			},
			json:          "123.4",
			skipUnmarshal: true,
		},
		{
			data: &structpb.Value{
				Kind: &structpb.Value_StringValue{
					StringValue: "abc",
				},
			},
			json:          `"abc"`,
			skipUnmarshal: true,
		},
		{
			data: &structpb.Value{
				Kind: &structpb.Value_BoolValue{
					BoolValue: true,
				},
			},
			json:          "true",
			skipUnmarshal: true,
		},
		{
			data: &structpb.Struct{
				Fields: map[string]*structpb.Value{
					"foo_bar": {
						Kind: &structpb.Value_BoolValue{
							BoolValue: true,
						},
					},
				},
			},
			json:          `{"foo_bar":true}`,
			skipUnmarshal: true,
		},

		{
			data: wrapperspb.Bool(true),
			json: "true",
		},
		{
			data: wrapperspb.Double(123.456),
			json: "123.456",
		},
		{
			data: wrapperspb.Float(123.456),
			json: "123.456",
		},
		{
			data: wrapperspb.Int32(-123),
			json: "-123",
		},
		{
			data: wrapperspb.Int64(-123),
			json: `"-123"`,
		},
		{
			data: wrapperspb.UInt32(123),
			json: "123",
		},
		{
			data: wrapperspb.UInt64(123),
			json: `"123"`,
		},
		// TODO(yugui) Add other well-known types once jsonpb supports them
	}
)

func TestJSONPbUnmarshalNullField(t *testing.T) {
	var out map[string]interface{}

	const json = `{"foo": null}`
	marshaler := &runtime.JSONPb{}
	if err := marshaler.Unmarshal([]byte(json), &out); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	value, hasKey := out["foo"]
	if !hasKey {
		t.Fatalf("unmarshaled map did not have key 'foo'")
	}
	if value != nil {
		t.Fatalf("unexpected value: %v", value)
	}
}

func TestJSONPbMarshalRepeatedResponseBodyWithDefaults(t *testing.T) {
	m := runtime.JSONPb{MarshalOptions: protojson.MarshalOptions{EmitDefaultValues: true}}
	var msg examplepb.RepeatedResponseBodyOut
	got, err := m.Marshal(msg.GetResponse())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `[]` {
		t.Errorf("empty repeated response_body = %s, want []", got)
	}
}

func TestJSONPbMarshalResponseBodies(t *testing.T) {
	marshaler := &runtime.JSONPb{}
	for i, spec := range []struct {
		input           interface{}
		emitUnpopulated bool
		verifier        func(*testing.T, interface{}, []byte)
	}{
		{
			input: &examplepb.ResponseBodyOut{
				Response: &examplepb.ResponseBodyOut_Response{Data: "abcdef"},
			},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out examplepb.ResponseBodyOut
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, &out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			emitUnpopulated: true,
			input:           &examplepb.ResponseBodyOut{},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out examplepb.ResponseBodyOut
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, &out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: &examplepb.RepeatedResponseBodyOut_Response{},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, &out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			emitUnpopulated: true,
			input:           &examplepb.RepeatedResponseBodyOut_Response{},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, &out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: ([]*examplepb.RepeatedResponseBodyOut_Response)(nil),
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []*examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			emitUnpopulated: true,
			input:           ([]*examplepb.RepeatedResponseBodyOut_Response)(nil),
			verifier: func(t *testing.T, _ interface{}, json []byte) {
				var out []*examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff([]*examplepb.RepeatedResponseBodyOut_Response{}, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: []*examplepb.RepeatedResponseBodyOut_Response{},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []*examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: []string{"something"},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []string
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: []string{},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []string
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: ([]string)(nil),
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []string
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			emitUnpopulated: true,
			input:           ([]string)(nil),
			verifier: func(t *testing.T, _ interface{}, json []byte) {
				var out []string
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff([]string{}, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			input: []*examplepb.RepeatedResponseBodyOut_Response{
				{},
				{
					Data: "abc",
					Type: examplepb.RepeatedResponseBodyOut_Response_A,
				},
			},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []*examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
		{
			emitUnpopulated: true,
			input: []*examplepb.RepeatedResponseBodyOut_Response{
				{},
				{
					Data: "abc",
					Type: examplepb.RepeatedResponseBodyOut_Response_B,
				},
			},
			verifier: func(t *testing.T, input interface{}, json []byte) {
				var out []*examplepb.RepeatedResponseBodyOut_Response
				err := marshaler.Unmarshal(json, &out)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				diff := cmp.Diff(input, out, protocmp.Transform())
				if diff != "" {
					t.Errorf("json not equal:\n%s", diff)
				}
			},
		},
	} {

		t.Run(strconv.Itoa(i), func(t *testing.T) {
			m := runtime.JSONPb{
				MarshalOptions: protojson.MarshalOptions{
					EmitUnpopulated: spec.emitUnpopulated,
				},
			}
			val := spec.input
			buf, err := m.Marshal(val)
			if err != nil {
				t.Errorf("m.Marshal(%v) failed with %v; want success; spec=%v", val, err, spec)
			}
			if spec.verifier != nil {
				spec.verifier(t, spec.input, buf)
			}
		})
	}
}

func TestJSONPbMarshalNullValue(t *testing.T) {
	const null = structpb.NullValue_NULL_VALUE
	for _, useEnumNumbers := range []bool{false, true} {
		m := &runtime.JSONPb{MarshalOptions: protojson.MarshalOptions{UseEnumNumbers: useEnumNumbers}}
		for _, tc := range []struct {
			name string
			in   any
			want string
		}{
			{"scalar", null, `null`},
			{"pointer", null.Enum(), `null`},
			{"list", []structpb.NullValue{null, null}, `[null,null]`},
			{"map", map[string]structpb.NullValue{"key": null}, `{"key":null}`},
		} {
			t.Run(tc.name+"/UseEnumNumbers="+strconv.FormatBool(useEnumNumbers), func(t *testing.T) {
				got, err := m.Marshal(tc.in)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.want {
					t.Errorf("Marshal(%#v) = %q, want %q", tc.in, got, tc.want)
				}
			})
		}
	}
}

func TestJSONPbDecoderSymbolicEnum(t *testing.T) {
	m := runtime.JSONPb{}
	var got examplepb.NumericEnum
	if err := m.NewDecoder(strings.NewReader(`"ONE"`)).Decode(&got); err != nil {
		t.Fatalf("Decode(%q) failed with %v; want success", `"ONE"`, err)
	}
	if got != examplepb.NumericEnum_ONE {
		t.Errorf("got %v; want %v", got, examplepb.NumericEnum_ONE)
	}

	var list []examplepb.NumericEnum
	if err := m.NewDecoder(strings.NewReader(`["ONE","ZERO",1]`)).Decode(&list); err != nil {
		t.Fatalf("Decode list failed with %v; want success", err)
	}
	if want := []examplepb.NumericEnum{examplepb.NumericEnum_ONE, examplepb.NumericEnum_ZERO, examplepb.NumericEnum_ONE}; !reflect.DeepEqual(list, want) {
		t.Errorf("got %v; want %v", list, want)
	}

	if err := m.NewDecoder(strings.NewReader(`null`)).Decode(&got); err != nil || got != examplepb.NumericEnum_ONE {
		t.Errorf("Decode(null) = %v, %v; want the value left as %v", got, err, examplepb.NumericEnum_ONE)
	}

	if err := m.NewDecoder(strings.NewReader(`"NOT_A_VALUE"`)).Decode(&got); err == nil {
		t.Errorf("Decode of an unknown enum name succeeded; want an error")
	}

	discard := runtime.JSONPb{UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true}}
	if err := discard.NewDecoder(strings.NewReader(`"NOT_A_VALUE"`)).Decode(&got); err != nil || got != examplepb.NumericEnum_ONE {
		t.Errorf("Decode of an unknown enum name with DiscardUnknown = %v, %v; want the value left as %v", got, err, examplepb.NumericEnum_ONE)
	}

	var m2 map[string]examplepb.NumericEnum
	if err := m.NewDecoder(strings.NewReader(`{"a":"ONE","b":0}`)).Decode(&m2); err != nil {
		t.Fatalf("Decode map failed with %v; want success", err)
	}
	if want := map[string]examplepb.NumericEnum{"a": examplepb.NumericEnum_ONE, "b": examplepb.NumericEnum_ZERO}; !reflect.DeepEqual(m2, want) {
		t.Errorf("got %v; want %v", m2, want)
	}

	// Like protojson, a null list item or map value is an error.
	for _, in := range []string{`[null]`, `[ "ONE", null ]`} {
		var l []examplepb.NumericEnum
		if err := m.NewDecoder(strings.NewReader(in)).Decode(&l); err == nil {
			t.Errorf("Decode(%s) = %v; want an error", in, l)
		}
	}
	var mn map[string]examplepb.NumericEnum
	if err := m.NewDecoder(strings.NewReader(`{"a":null}`)).Decode(&mn); err == nil {
		t.Errorf("Decode({\"a\":null}) = %v; want an error", mn)
	}
	// google.protobuf.NullValue is the exception: null is its value.
	var nv []structpb.NullValue
	if err := m.NewDecoder(strings.NewReader(`[null]`)).Decode(&nv); err != nil || !reflect.DeepEqual(nv, []structpb.NullValue{structpb.NullValue_NULL_VALUE}) {
		t.Errorf("Decode([null]) into []structpb.NullValue = %v, %v; want [NULL_VALUE]", nv, err)
	}
}

func TestJSONPbDiscardUnknownEnumItems(t *testing.T) {
	m := runtime.JSONPb{UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true}}
	got := examplepb.NumericEnum_ONE
	if err := m.Unmarshal([]byte(`"UNKNOWN"`), &got); err != nil || got != examplepb.NumericEnum_ONE {
		t.Errorf("Unmarshal of unknown name = %v, %v; want ONE, nil", got, err)
	}
	if err := m.Unmarshal([]byte(`"UNKNOWN" 1`), &got); err == nil {
		t.Error("Unmarshal accepted trailing data after a discarded enum")
	}

	const list = `["ONE","UNKNOWN","ZERO",42]`
	const object = `{"keep":"ZERO","skip":"UNKNOWN","number":42}`

	// Decoding a field selected by the HTTP body should give the same values
	// as decoding that field inside the request message.
	var want examplepb.ABitOfEverything
	if err := m.Unmarshal([]byte(`{"repeatedEnumValue":`+list+`,"mapValue":`+object+`}`), &want); err != nil {
		t.Fatal(err)
	}

	var items []examplepb.NumericEnum
	if err := m.NewDecoder(strings.NewReader(list)).Decode(&items); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want.GetRepeatedEnumValue(), items); diff != "" {
		t.Errorf("repeated enum mismatch (-want +got):\n%s", diff)
	}

	var entries map[string]examplepb.NumericEnum
	if err := m.Unmarshal([]byte(object), &entries); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want.GetMapValue(), entries); diff != "" {
		t.Errorf("enum map mismatch (-want +got):\n%s", diff)
	}
}

func TestJSONPbUnmarshalOptionalEnumPointer(t *testing.T) {
	m := runtime.JSONPb{}
	discard := runtime.JSONPb{UnmarshalOptions: protojson.UnmarshalOptions{DiscardUnknown: true}}

	// Unmarshaling null into an optional enum pointer leaves it nil, matching protojson.
	var p *examplepb.NumericEnum
	if err := m.Unmarshal([]byte(`null`), &p); err != nil {
		t.Fatalf("Unmarshal(null, &p) error = %v; want nil", err)
	}
	if p != nil {
		t.Errorf("Unmarshal(null, &p) = %v; want nil", *p)
	}

	// Unmarshaling null into a preset optional enum pointer clears it to nil.
	one := examplepb.NumericEnum_ONE
	p = &one
	if err := m.NewDecoder(strings.NewReader(`null`)).Decode(&p); err != nil {
		t.Fatalf("Decode(null, &p) error = %v; want nil", err)
	}
	if p != nil {
		t.Errorf("Decode(null, &p) on preset pointer = %v; want nil", *p)
	}

	// DiscardUnknown on an unknown name leaves a nil pointer nil and a preset pointer unchanged.
	p = nil
	if err := discard.Unmarshal([]byte(`"UNKNOWN"`), &p); err != nil {
		t.Fatalf("Unmarshal(UNKNOWN, &p) error = %v; want nil", err)
	}
	if p != nil {
		t.Errorf("Unmarshal(UNKNOWN, &p) with DiscardUnknown = %v; want nil", *p)
	}
	p = &one
	if err := discard.NewDecoder(strings.NewReader(`"UNKNOWN"`)).Decode(&p); err != nil {
		t.Fatalf("Decode(UNKNOWN, &p) error = %v; want nil", err)
	}
	if p == nil || *p != examplepb.NumericEnum_ONE {
		t.Errorf("Decode(UNKNOWN, &p) on preset pointer = %v; want ONE", p)
	}

	// An invalid enum leaves a nil pointer nil on error.
	p = nil
	if err := m.Unmarshal([]byte(`"UNKNOWN"`), &p); err == nil {
		t.Error("Unmarshal(UNKNOWN, &p) succeeded; want error")
	} else if p != nil {
		t.Errorf("Unmarshal(UNKNOWN, &p) mutated nil pointer to %v on error", *p)
	}

	// Valid enum names and numbers still populate the pointer.
	p = nil
	if err := m.Unmarshal([]byte(`"ONE"`), &p); err != nil {
		t.Fatalf("Unmarshal(ONE, &p) error = %v; want nil", err)
	}
	if p == nil || *p != examplepb.NumericEnum_ONE {
		t.Errorf("Unmarshal(ONE, &p) = %v; want ONE", p)
	}

	// google.protobuf.NullValue is represented by JSON null, so null sets it,
	// while a discarded unknown name still leaves a nil pointer nil.
	var nv *structpb.NullValue
	if err := m.Unmarshal([]byte(`null`), &nv); err != nil {
		t.Fatalf("Unmarshal(null, &nv) error = %v; want nil", err)
	}
	if nv == nil || *nv != structpb.NullValue_NULL_VALUE {
		t.Errorf("Unmarshal(null, &nv) = %v; want non-nil NULL_VALUE", nv)
	}
	nv = nil
	if err := discard.Unmarshal([]byte(`"UNKNOWN"`), &nv); err != nil {
		t.Fatalf("Unmarshal(UNKNOWN, &nv) error = %v; want nil", err)
	}
	if nv != nil {
		t.Errorf("Unmarshal(UNKNOWN, &nv) with DiscardUnknown = %v; want nil", *nv)
	}
}

func TestJSONPbUnmarshalRejectsTrailingData(t *testing.T) {
	// Unmarshal is handed one whole message, so anything after the first JSON
	// value is a malformed body. protojson and encoding/json both refuse it.
	for _, data := range []string{
		`{"id":"a"}{"id":"b"}`,
		`{"id":"a"} garbage`,
		`{"id":"a"},{"id":"b"}`,
		`{"id":"a"}]`,
		`{"id":"a"} null`,
	} {
		t.Run(data, func(t *testing.T) {
			var msg examplepb.SimpleMessage
			if err := (&runtime.JSONPb{}).Unmarshal([]byte(data), &msg); err == nil {
				t.Errorf("runtime.JSONPb{}.Unmarshal(%q, &msg) succeeded with Id %q; want an error", data, msg.GetId())
			}
		})
	}
}

func TestJSONPbUnmarshalAcceptsSurroundingSpace(t *testing.T) {
	// Whitespace around the value is not trailing data.
	for _, data := range []string{`{"id":"a"}`, ` {"id":"a"} `, "\n{\"id\":\"a\"}\n\t"} {
		t.Run(data, func(t *testing.T) {
			var msg examplepb.SimpleMessage
			if err := (&runtime.JSONPb{}).Unmarshal([]byte(data), &msg); err != nil {
				t.Errorf("runtime.JSONPb{}.Unmarshal(%q, &msg) failed with %v; want success", data, err)
			} else if msg.GetId() != "a" {
				t.Errorf("runtime.JSONPb{}.Unmarshal(%q, &msg) produced Id %q; want %q", data, msg.GetId(), "a")
			}
		})
	}
}

func TestJSONPbDecoderStillReadsAStream(t *testing.T) {
	// The streaming decoder must keep reading one value per call: a
	// client-streaming handler sends several messages on one body.
	dec := (&runtime.JSONPb{}).NewDecoder(strings.NewReader(`{"id":"a"}{"id":"b"}`))
	for _, want := range []string{"a", "b"} {
		var msg examplepb.SimpleMessage
		if err := dec.Decode(&msg); err != nil {
			t.Fatalf("Decode() failed with %v; want Id %q", err, want)
		}
		if msg.GetId() != want {
			t.Errorf("Decode() produced Id %q; want %q", msg.GetId(), want)
		}
	}
}

type countingBodyReader struct {
	r io.Reader
	n int
}

func (c *countingBodyReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestJSONPbDecodeThroughIOReaderFactoryDoesNotBufferMalformedBody(t *testing.T) {
	for _, body := range [][]byte{
		append([]byte("x"), bytes.Repeat([]byte(" "), 1<<20)...),
		append([]byte(`{"unknown":1}`), bytes.Repeat([]byte(" "), 1<<20)...),
	} {
		src := &countingBodyReader{r: bytes.NewReader(body)}
		newReader, err := utilities.IOReaderFactory(src)
		if err != nil {
			t.Fatalf("IOReaderFactory() error = %v; want nil", err)
		}
		dec := (&runtime.JSONPb{}).NewDecoder(newReader())
		var msg examplepb.SimpleMessage
		if err := dec.Decode(&msg); err == nil {
			t.Fatalf("Decode(%q...) succeeded; want error", body[:min(len(body), 16)])
		}
		if src.n > 1024 {
			t.Fatalf("Decode(%q...) consumed %d bytes; want at most 1024", body[:min(len(body), 16)], src.n)
		}
	}
}
