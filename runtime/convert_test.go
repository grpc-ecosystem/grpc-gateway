package runtime_test

import (
	"math"
	"reflect"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestConvertTimestamp(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		output  *timestamppb.Timestamp
		wanterr bool
	}{
		{
			name:  "a valid RFC3339 timestamp",
			input: `"2016-05-10T10:19:13.123Z"`,
			output: &timestamppb.Timestamp{
				Seconds: 1462875553,
				Nanos:   123000000,
			},
			wanterr: false,
		},
		{
			name:  "a valid RFC3339 timestamp without double quotation",
			input: "2016-05-10T10:19:13.123Z",
			output: &timestamppb.Timestamp{
				Seconds: 1462875553,
				Nanos:   123000000,
			},
			wanterr: false,
		},
		{
			name:    "invalid timestamp",
			input:   `"05-10-2016T10:19:13.123Z"`,
			output:  nil,
			wanterr: true,
		},
		{
			name:    "JSON number",
			input:   "123",
			output:  nil,
			wanterr: true,
		},
		{
			name:    "JSON bool",
			input:   "true",
			output:  nil,
			wanterr: true,
		},
	}

	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			ts, err := runtime.Timestamp(spec.input)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !proto.Equal(ts, spec.output):
				t.Errorf(
					"when testing %s; got\n%#v\nexpected\n%#v",
					spec.name,
					ts,
					spec.output,
				)
			}
		})
	}
}

func TestConvertDuration(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		output  *durationpb.Duration
		wanterr bool
	}{
		{
			name:  "a valid duration",
			input: `"123.456s"`,
			output: &durationpb.Duration{
				Seconds: 123,
				Nanos:   456000000,
			},
			wanterr: false,
		},
		{
			name:  "a valid duration without double quotation",
			input: "123.456s",
			output: &durationpb.Duration{
				Seconds: 123,
				Nanos:   456000000,
			},
			wanterr: false,
		},
		{
			name:    "invalid duration",
			input:   `"123years"`,
			output:  nil,
			wanterr: true,
		},
		{
			name:    "JSON number",
			input:   "123",
			output:  nil,
			wanterr: true,
		},
		{
			name:    "JSON bool",
			input:   "true",
			output:  nil,
			wanterr: true,
		},
	}

	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			ts, err := runtime.Duration(spec.input)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !proto.Equal(ts, spec.output):
				t.Errorf(
					"when testing %s; got\n%#v\nexpected\n%#v",
					spec.name,
					ts,
					spec.output,
				)
			}
		})
	}
}

func TestConvertStringSlice(t *testing.T) {
	specs := []struct {
		name   string
		input  string
		sep    string
		output []string
	}{
		{name: "multiple values", input: "a,b,c", sep: ",", output: []string{"a", "b", "c"}},
		{name: "single value", input: "a", sep: ",", output: []string{"a"}},
		{name: "custom separator", input: "a|b", sep: "|", output: []string{"a", "b"}},
		{name: "empty string yields one empty element", input: "", sep: ",", output: []string{""}},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.StringSlice(spec.input, spec.sep)
			if err != nil {
				t.Errorf("got error %v, want nil", err)
			}
			if !reflect.DeepEqual(got, spec.output) {
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertBoolSlice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []bool
		wanterr bool
	}{
		{name: "valid values", input: "true,false,1,0", sep: ",", output: []bool{true, false, true, false}},
		{name: "single value", input: "true", sep: ",", output: []bool{true}},
		{name: "invalid element", input: "true,notabool", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.BoolSlice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertFloat64Slice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []float64
		wanterr bool
	}{
		{name: "valid values", input: "1.5,2,-3.25", sep: ",", output: []float64{1.5, 2, -3.25}},
		{name: "single value", input: "1.5", sep: ",", output: []float64{1.5}},
		{name: "invalid element", input: "1.5,notafloat", sep: ",", wanterr: true},
		{name: "hex not accepted", input: "0x1p4", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0.5", sep: ",", wanterr: true},
		{name: "alternate infinity spelling not accepted", input: "Inf", sep: ",", wanterr: true},
		{name: "canonical infinity accepted", input: "Infinity", sep: ",", output: []float64{math.Inf(1)}},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Float64Slice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertFloat32Slice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []float32
		wanterr bool
	}{
		{name: "valid values", input: "1.5,2,-3.25", sep: ",", output: []float32{1.5, 2, -3.25}},
		{name: "single value", input: "1.5", sep: ",", output: []float32{1.5}},
		{name: "invalid element", input: "1.5,notafloat", sep: ",", wanterr: true},
		{name: "hex not accepted", input: "0x1p4", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0.5", sep: ",", wanterr: true},
		{name: "alternate infinity spelling not accepted", input: "Inf", sep: ",", wanterr: true},
		{name: "canonical infinity accepted", input: "Infinity", sep: ",", output: []float32{float32(math.Inf(1))}},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Float32Slice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

// Float query and path parameters must accept exactly the spellings the proto3
// JSON mapping accepts, so that a value bound from a URL can't differ from the
// same value sent in the request body.
func TestConvertFloatJSONNumberSyntax(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		output  float64
		wantNaN bool
		wanterr bool
	}{
		// Accepted: JSON numbers, plus the three exact non-finite spellings.
		{name: "integer", input: "5", output: 5},
		{name: "zero", input: "0", output: 0},
		{name: "negative zero", input: "-0", output: 0},
		{name: "decimal", input: "1.5", output: 1.5},
		{name: "negative decimal", input: "-1.5", output: -1.5},
		{name: "zero before the point", input: "0.5", output: 0.5},
		{name: "exponent", input: "1e2", output: 100},
		{name: "capital exponent", input: "1E2", output: 100},
		{name: "explicitly signed exponent", input: "1e+2", output: 100},
		{name: "negative exponent", input: "25e-2", output: 0.25},
		{name: "infinity", input: "Infinity", output: math.Inf(1)},
		{name: "negative infinity", input: "-Infinity", output: math.Inf(-1)},
		{name: "not a number", input: "NaN", wantNaN: true},

		// Rejected: everything strconv.ParseFloat accepts that protojson does not.
		{name: "leading plus not accepted", input: "+1.5", wanterr: true},
		{name: "plus zero not accepted", input: "+0", wanterr: true},
		{name: "leading point not accepted", input: ".5", wanterr: true},
		{name: "trailing point not accepted", input: "5.", wanterr: true},
		{name: "trailing point after one not accepted", input: "1.", wanterr: true},
		{name: "leading zeroes not accepted", input: "01", wanterr: true},
		{name: "negative leading zeroes not accepted", input: "-01", wanterr: true},
		{name: "hex not accepted", input: "0x1p4", wanterr: true},
		{name: "underscores not accepted", input: "1_0", wanterr: true},
		{name: "alternate infinity spelling not accepted", input: "Inf", wanterr: true},
		{name: "signed infinity not accepted", input: "+Infinity", wanterr: true},
		{name: "lowercase infinity not accepted", input: "infinity", wanterr: true},
		{name: "lowercase nan not accepted", input: "nan", wanterr: true},
		{name: "empty string not accepted", input: "", wanterr: true},
		{name: "bare minus not accepted", input: "-", wanterr: true},
		{name: "bare exponent not accepted", input: "1e", wanterr: true},
		{name: "exponent without digits not accepted", input: "1e+", wanterr: true},
		{name: "trailing characters not accepted", input: "1e2.0", wanterr: true},
		{name: "out of range not accepted", input: "1e400", wanterr: true},
	}

	// Every float entry point goes through the same parser, so hold them all to
	// the same table. The outputs above are exact in both float32 and float64.
	parsers := []struct {
		name  string
		parse func(string) (float64, error)
	}{
		{name: "Float64", parse: runtime.Float64},
		{name: "Float32", parse: func(s string) (float64, error) {
			v, err := runtime.Float32(s)
			return float64(v), err
		}},
		{name: "DoubleValue", parse: func(s string) (float64, error) {
			v, err := runtime.DoubleValue(s)
			return v.GetValue(), err
		}},
		{name: "FloatValue", parse: func(s string) (float64, error) {
			v, err := runtime.FloatValue(s)
			return float64(v.GetValue()), err
		}},
	}

	for _, spec := range specs {
		for _, parser := range parsers {
			t.Run(parser.name+"/"+spec.name, func(t *testing.T) {
				got, err := parser.parse(spec.input)
				switch {
				case err != nil && !spec.wanterr:
					t.Errorf("got error %v, want nil", err)
				case err == nil && spec.wanterr:
					t.Errorf("got %v, want an error", got)
				case spec.wanterr:
				case spec.wantNaN && !math.IsNaN(got):
					t.Errorf("got %v, want NaN", got)
				case !spec.wantNaN && got != spec.output:
					t.Errorf("got %v, want %v", got, spec.output)
				}
			})
		}
	}
}

// Integer query and path parameters must accept the same spellings the proto3
// JSON mapping accepts, so that a value bound from a URL can't differ from the
// same value sent in the request body.
func TestConvertIntJSONNumberForms(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		output  int64
		wanterr bool
	}{
		// Plain digits, as before.
		{name: "digits", input: "5", output: 5},
		{name: "zero", input: "0", output: 0},
		{name: "negative", input: "-5", output: -5},

		// JSON numbers that denote an integer, which protojson accepts in a
		// request body and strconv.ParseInt alone rejects.
		{name: "negative zero", input: "-0", output: 0},
		{name: "exponent", input: "1e2", output: 100},
		{name: "capital exponent", input: "1E2", output: 100},
		{name: "explicitly signed exponent", input: "1e+2", output: 100},
		{name: "fraction and exponent", input: "1.0e2", output: 100},
		{name: "fraction absorbed by exponent", input: "1.5e1", output: 15},
		{name: "negative with exponent", input: "-1e2", output: -100},
		{name: "trailing zero fraction", input: "5.0", output: 5},
		{name: "zero fraction", input: "0.0", output: 0},
		{name: "negative exponent cancels digits", input: "100e-2", output: 1},
		{name: "negative exponent shifts digits", input: "1230e-1", output: 123},

		// Still rejected.
		// Not JSON numbers, though strconv.ParseInt reads them: protojson
		// rejects both in a request body, so a query or path parameter has to
		// reject them too.
		{name: "leading plus not accepted", input: "+1", wanterr: true},
		{name: "plus zero not accepted", input: "+0", wanterr: true},
		{name: "leading zero not accepted", input: "010", wanterr: true},
		{name: "bare leading zero not accepted", input: "01", wanterr: true},
		{name: "negative leading zero not accepted", input: "-010", wanterr: true},
		{name: "not integral", input: "2.1", wanterr: true},
		{name: "fraction from negative exponent", input: "1e-2", wanterr: true},
		{name: "non-zero digit shifted out", input: "10e-2", wanterr: true},
		{name: "exponent out of range", input: "1e400", wanterr: true},
		{name: "hex not accepted", input: "0x5", wanterr: true},
		{name: "underscores not accepted", input: "1_0", wanterr: true},
		{name: "trailing point not accepted", input: "1.", wanterr: true},
		{name: "leading point not accepted", input: ".5", wanterr: true},
		{name: "trailing characters not accepted", input: "1e2.0", wanterr: true},
		{name: "empty string not accepted", input: "", wanterr: true},
		{name: "not a number at all", input: "notanint", wanterr: true},
		// protojson reads "1e" as 1, but it is not a JSON number: RFC 7159
		// requires at least one digit after the e. Stay with the grammar.
		{name: "exponent without digits not accepted", input: "1e", wanterr: true},
	}

	// Every value above fits in an int32, so hold all the signed entry points
	// to the same table.
	parsers := []struct {
		name  string
		parse func(string) (int64, error)
	}{
		{name: "Int64", parse: runtime.Int64},
		{name: "Int32", parse: func(s string) (int64, error) {
			v, err := runtime.Int32(s)
			return int64(v), err
		}},
		{name: "Int64Value", parse: func(s string) (int64, error) {
			v, err := runtime.Int64Value(s)
			return v.GetValue(), err
		}},
		{name: "Int32Value", parse: func(s string) (int64, error) {
			v, err := runtime.Int32Value(s)
			return int64(v.GetValue()), err
		}},
	}

	for _, spec := range specs {
		for _, parser := range parsers {
			t.Run(parser.name+"/"+spec.name, func(t *testing.T) {
				got, err := parser.parse(spec.input)
				switch {
				case err != nil && !spec.wanterr:
					t.Errorf("got error %v, want %v", err, spec.output)
				case err == nil && spec.wanterr:
					t.Errorf("got %v, want an error", got)
				case !spec.wanterr && got != spec.output:
					t.Errorf("got %v, want %v", got, spec.output)
				}
			})
		}
	}
}

// See TestConvertIntJSONNumberForms. Unsigned fields differ in one way worth
// pinning separately: proto3 JSON accepts "-0" for them but no other negative.
func TestConvertUintJSONNumberForms(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		output  uint64
		wanterr bool
	}{
		{name: "digits", input: "5", output: 5},
		{name: "zero", input: "0", output: 0},
		{name: "negative zero", input: "-0", output: 0},
		{name: "negative zero fraction", input: "-0.0", output: 0},
		{name: "exponent", input: "1e2", output: 100},
		{name: "trailing zero fraction", input: "5.0", output: 5},
		{name: "fraction absorbed by exponent", input: "1.5e1", output: 15},
		{name: "negative exponent shifts digits", input: "1230e-1", output: 123},

		{name: "leading zero not accepted", input: "010", wanterr: true},
		{name: "bare leading zero not accepted", input: "01", wanterr: true},
		{name: "leading plus not accepted", input: "+1", wanterr: true},
		{name: "negative not accepted", input: "-1", wanterr: true},
		{name: "negative with exponent not accepted", input: "-1e2", wanterr: true},
		{name: "not integral", input: "2.1", wanterr: true},
		{name: "hex not accepted", input: "0x5", wanterr: true},
		{name: "underscores not accepted", input: "1_0", wanterr: true},
		{name: "empty string not accepted", input: "", wanterr: true},
	}

	parsers := []struct {
		name  string
		parse func(string) (uint64, error)
	}{
		{name: "Uint64", parse: runtime.Uint64},
		{name: "Uint32", parse: func(s string) (uint64, error) {
			v, err := runtime.Uint32(s)
			return uint64(v), err
		}},
		{name: "UInt64Value", parse: func(s string) (uint64, error) {
			v, err := runtime.UInt64Value(s)
			return v.GetValue(), err
		}},
		{name: "UInt32Value", parse: func(s string) (uint64, error) {
			v, err := runtime.UInt32Value(s)
			return uint64(v.GetValue()), err
		}},
	}

	for _, spec := range specs {
		for _, parser := range parsers {
			t.Run(parser.name+"/"+spec.name, func(t *testing.T) {
				got, err := parser.parse(spec.input)
				switch {
				case err != nil && !spec.wanterr:
					t.Errorf("got error %v, want %v", err, spec.output)
				case err == nil && spec.wanterr:
					t.Errorf("got %v, want an error", got)
				case !spec.wanterr && got != spec.output:
					t.Errorf("got %v, want %v", got, spec.output)
				}
			})
		}
	}
}

// An exponent form must be shifted on the digits, not by way of a float64: a
// value above 2^53 has to stay exact, and one out of range for the field has to
// fail rather than round into range.
func TestConvertIntExponentPrecision(t *testing.T) {
	t.Run("int64 keeps digits beyond float64 precision", func(t *testing.T) {
		// Rounded through a float64 this would become 9223372036854775808,
		// which overflows int64.
		got, err := runtime.Int64("9.223372036854775807e18")
		if err != nil || got != math.MaxInt64 {
			t.Errorf("got %v, %v; want %v, nil", got, err, int64(math.MaxInt64))
		}
	})
	t.Run("int64 keeps an odd value above 2^53", func(t *testing.T) {
		got, err := runtime.Int64("9007199254740993")
		if err != nil || got != 9007199254740993 {
			t.Errorf("got %v, %v; want 9007199254740993, nil", got, err)
		}
	})
	t.Run("uint64 keeps its maximum", func(t *testing.T) {
		got, err := runtime.Uint64("1.8446744073709551615e19")
		if err != nil || got != math.MaxUint64 {
			t.Errorf("got %v, %v; want %v, nil", got, err, uint64(math.MaxUint64))
		}
	})

	overflow := []struct {
		name  string
		parse func(string) error
		input string
	}{
		{name: "int64 above max", input: "9223372036854775808", parse: func(s string) error {
			_, err := runtime.Int64(s)
			return err
		}},
		{name: "int64 exponent above max", input: "1e19", parse: func(s string) error {
			_, err := runtime.Int64(s)
			return err
		}},
		{name: "int32 exponent above max", input: "2.147483648e9", parse: func(s string) error {
			_, err := runtime.Int32(s)
			return err
		}},
		{name: "uint32 exponent above max", input: "4.294967296e9", parse: func(s string) error {
			_, err := runtime.Uint32(s)
			return err
		}},
		{name: "uint64 exponent above max", input: "1.8446744073709551616e19", parse: func(s string) error {
			_, err := runtime.Uint64(s)
			return err
		}},
	}
	for _, spec := range overflow {
		t.Run(spec.name, func(t *testing.T) {
			if err := spec.parse(spec.input); err == nil {
				t.Errorf("got nil error for %q, want an error", spec.input)
			}
		})
	}

	inRange := []struct {
		name  string
		parse func(string) (int64, error)
		input string
		want  int64
	}{
		{name: "int32 at max", input: "2.147483647e9", want: math.MaxInt32, parse: func(s string) (int64, error) {
			v, err := runtime.Int32(s)
			return int64(v), err
		}},
		{name: "int32 at min", input: "-2.147483648e9", want: math.MinInt32, parse: func(s string) (int64, error) {
			v, err := runtime.Int32(s)
			return int64(v), err
		}},
	}
	for _, spec := range inRange {
		t.Run(spec.name, func(t *testing.T) {
			got, err := spec.parse(spec.input)
			if err != nil || got != spec.want {
				t.Errorf("got %v, %v; want %v, nil", got, err, spec.want)
			}
		})
	}
}

func TestConvertInt64Slice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []int64
		wanterr bool
	}{
		{name: "valid values", input: "1,-2,3", sep: ",", output: []int64{1, -2, 3}},
		{name: "single value", input: "42", sep: ",", output: []int64{42}},
		{name: "invalid element", input: "1,notanint", sep: ",", wanterr: true},
		{name: "hex not accepted", input: "0x10", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0", sep: ",", wanterr: true},
		{name: "leading zero not accepted", input: "010", sep: ",", wanterr: true},
		{name: "leading plus not accepted", input: "+1", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Int64Slice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertInt32Slice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []int32
		wanterr bool
	}{
		{name: "valid values", input: "1,-2,3", sep: ",", output: []int32{1, -2, 3}},
		{name: "single value", input: "42", sep: ",", output: []int32{42}},
		{name: "invalid element", input: "1,notanint", sep: ",", wanterr: true},
		{name: "overflows int32", input: "2147483648", sep: ",", wanterr: true},
		{name: "hex not accepted", input: "0x10", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0", sep: ",", wanterr: true},
		{name: "leading zero not accepted", input: "010", sep: ",", wanterr: true},
		{name: "leading plus not accepted", input: "+1", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Int32Slice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertUint64Slice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []uint64
		wanterr bool
	}{
		{name: "valid values", input: "1,2,3", sep: ",", output: []uint64{1, 2, 3}},
		{name: "single value", input: "42", sep: ",", output: []uint64{42}},
		{name: "invalid element", input: "1,-2", sep: ",", wanterr: true},
		{name: "hex not accepted", input: "0x10", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0", sep: ",", wanterr: true},
		{name: "leading zero not accepted", input: "010", sep: ",", wanterr: true},
		{name: "leading plus not accepted", input: "+1", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Uint64Slice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertUint32Slice(t *testing.T) {
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []uint32
		wanterr bool
	}{
		{name: "valid values", input: "1,2,3", sep: ",", output: []uint32{1, 2, 3}},
		{name: "single value", input: "42", sep: ",", output: []uint32{42}},
		{name: "invalid element", input: "1,-2", sep: ",", wanterr: true},
		{name: "overflows uint32", input: "4294967296", sep: ",", wanterr: true},
		{name: "hex not accepted", input: "0x10", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0", sep: ",", wanterr: true},
		{name: "leading zero not accepted", input: "010", sep: ",", wanterr: true},
		{name: "leading plus not accepted", input: "+1", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Uint32Slice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertBytes(t *testing.T) {
	// 0xfb, 0xff encodes to "+/8=" in standard base64 and "-_8=" in URL-safe base64.
	specs := []struct {
		name    string
		input   string
		output  []byte
		wanterr bool
	}{
		{name: "standard padded", input: "+/8=", output: []byte{0xfb, 0xff}},
		{name: "standard unpadded", input: "+/8", output: []byte{0xfb, 0xff}},
		{name: "URL-safe padded", input: "-_8=", output: []byte{0xfb, 0xff}},
		{name: "URL-safe unpadded", input: "-_8", output: []byte{0xfb, 0xff}},
		{name: "no padding needed", input: "Zm9v", output: []byte("foo")},
		{name: "single byte unpadded", input: "AQ", output: []byte{0x01}},
		{name: "empty", input: "", output: []byte{}},
		{name: "mixed alphabets", input: "+_8=", wanterr: true},
		{name: "partial padding", input: "AQ=", wanterr: true},
		{name: "invalid length", input: "A", wanterr: true},
		{name: "invalid characters", input: "!!!!", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.Bytes(spec.input)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertBytesSlice(t *testing.T) {
	// "Zm9v" and "YmFy" are base64 for "foo" and "bar".
	specs := []struct {
		name    string
		input   string
		sep     string
		output  [][]byte
		wanterr bool
	}{
		{name: "valid values", input: "Zm9v,YmFy", sep: ",", output: [][]byte{[]byte("foo"), []byte("bar")}},
		{name: "single value", input: "Zm9v", sep: ",", output: [][]byte{[]byte("foo")}},
		{name: "unpadded URL-safe values", input: "-_8,AQ", sep: ",", output: [][]byte{{0xfb, 0xff}, {0x01}}},
		{name: "invalid base64 element", input: "Zm9v,!!!!", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.BytesSlice(spec.input, spec.sep)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertEnumSlice(t *testing.T) {
	enumValMap := map[string]int32{"A": 0, "B": 1, "C": 2}
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []int32
		wanterr bool
	}{
		{name: "by name", input: "A,C", sep: ",", output: []int32{0, 2}},
		{name: "by numeric value", input: "0,2", sep: ",", output: []int32{0, 2}},
		{name: "mixed name and value", input: "A,1", sep: ",", output: []int32{0, 1}},
		{name: "unknown name", input: "A,Z", sep: ",", wanterr: true},
		{name: "numeric value out of range", input: "0,9", sep: ",", wanterr: true},
		{name: "hex numeric not accepted", input: "0x2", sep: ",", wanterr: true},
		{name: "underscores not accepted", input: "1_0", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.EnumSlice(spec.input, spec.sep, enumValMap)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertOpenEnum(t *testing.T) {
	enumValMap := map[string]int32{"A": 0, "B": 1, "C": 2}
	specs := []struct {
		name    string
		input   string
		output  int32
		wanterr bool
	}{
		{name: "by name", input: "C", output: 2},
		{name: "by known numeric value", input: "1", output: 1},
		{name: "unknown numeric value", input: "9", output: 9},
		{name: "unknown negative numeric value", input: "-5", output: -5},
		{name: "unknown name", input: "Z", wanterr: true},
		{name: "numeric value out of int32 range", input: "2147483648", wanterr: true},
		{name: "hex numeric not accepted", input: "0x2", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.OpenEnum(spec.input, enumValMap)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && got != spec.output:
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}

func TestConvertOpenEnumSlice(t *testing.T) {
	enumValMap := map[string]int32{"A": 0, "B": 1, "C": 2}
	specs := []struct {
		name    string
		input   string
		sep     string
		output  []int32
		wanterr bool
	}{
		{name: "by name", input: "A,C", sep: ",", output: []int32{0, 2}},
		{name: "known and unknown numeric values", input: "0,9", sep: ",", output: []int32{0, 9}},
		{name: "unknown name", input: "A,Z", sep: ",", wanterr: true},
	}
	for _, spec := range specs {
		t.Run(spec.name, func(t *testing.T) {
			got, err := runtime.OpenEnumSlice(spec.input, spec.sep, enumValMap)
			switch {
			case err != nil && !spec.wanterr:
				t.Errorf("got error %v, want nil", err)
			case err == nil && spec.wanterr:
				t.Errorf("got nil error, want an error")
			case !spec.wanterr && !reflect.DeepEqual(got, spec.output):
				t.Errorf("got %v, want %v", got, spec.output)
			}
		})
	}
}
