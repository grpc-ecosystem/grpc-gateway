package runtime

import (
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// String just returns the given string.
// It is just for compatibility to other types.
func String(val string) (string, error) {
	return val, nil
}

// StringSlice converts 'val' where individual strings are separated by
// 'sep' into a string slice.
func StringSlice(val, sep string) ([]string, error) {
	return strings.Split(val, sep), nil
}

// Bool converts the given string representation of a boolean value into bool.
func Bool(val string) (bool, error) {
	return strconv.ParseBool(val)
}

// BoolSlice converts 'val' where individual booleans are separated by
// 'sep' into a bool slice.
func BoolSlice(val, sep string) ([]bool, error) {
	s := strings.Split(val, sep)
	values := make([]bool, len(s))
	for i, v := range s {
		value, err := Bool(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// parseFloat parses a floating point value the way the proto3 JSON mapping
// does: a JSON number, or the exact strings "Infinity", "-Infinity" and "NaN".
// strconv.ParseFloat additionally accepts hexadecimal floats ("0x1p4"),
// underscore digit separators ("1_000"), a leading plus ("+1.5"), leading
// zeroes ("01"), bare-point forms (".5" and "5.") and alternate infinity/NaN
// spellings ("Inf", "nan", "infinity"), none of which protojson (and so the
// request body and backend) accept. Reject those so a value bound from a query
// or path parameter can't differ from the same value sent in the body.
func parseFloat(val string, bitSize int) (float64, error) {
	switch val {
	case "Infinity":
		return math.Inf(1), nil
	case "-Infinity":
		return math.Inf(-1), nil
	case "NaN":
		return math.NaN(), nil
	}
	if !isJSONNumber(val) {
		return 0, fmt.Errorf("invalid syntax %q", val)
	}
	// A JSON number is always a valid Go float literal, so ParseFloat only
	// fails here when the value is out of range for bitSize.
	return strconv.ParseFloat(val, bitSize)
}

// isJSONNumber reports whether val is a JSON number as defined by RFC 7159
// section 6: an optional minus sign, an integer part that is either a single
// zero or a non-zero digit followed by any digits, an optional fraction of a
// point and at least one digit, and an optional exponent.
func isJSONNumber(val string) bool {
	s := strings.TrimPrefix(val, "-")

	// Integer part: a single zero, or a non-zero digit followed by any digits.
	switch {
	case s == "":
		return false
	case s[0] == '0':
		s = s[1:]
	case '1' <= s[0] && s[0] <= '9':
		s, _ = scanDigits(s)
	default:
		return false
	}

	// Optional fraction: a point followed by at least one digit.
	if strings.HasPrefix(s, ".") {
		var n int
		if s, n = scanDigits(s[1:]); n == 0 {
			return false
		}
	}

	// Optional exponent: an e or E, an optional sign and at least one digit.
	if s != "" && (s[0] == 'e' || s[0] == 'E') {
		s = s[1:]
		if s != "" && (s[0] == '+' || s[0] == '-') {
			s = s[1:]
		}
		var n int
		if s, n = scanDigits(s); n == 0 {
			return false
		}
	}

	return s == ""
}

// scanDigits returns s with any leading decimal digits removed, along with the
// number of digits removed.
func scanDigits(s string) (string, int) {
	i := 0
	for i < len(s) && '0' <= s[i] && s[i] <= '9' {
		i++
	}
	return s[i:], i
}

// Float64 converts the given string representation into representation of a floating point number into float64.
func Float64(val string) (float64, error) {
	return parseFloat(val, 64)
}

// Float64Slice converts 'val' where individual floating point numbers are separated by
// 'sep' into a float64 slice.
func Float64Slice(val, sep string) ([]float64, error) {
	s := strings.Split(val, sep)
	values := make([]float64, len(s))
	for i, v := range s {
		value, err := Float64(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Float32 converts the given string representation of a floating point number into float32.
func Float32(val string) (float32, error) {
	f, err := parseFloat(val, 32)
	if err != nil {
		return 0, err
	}
	return float32(f), nil
}

// Float32Slice converts 'val' where individual floating point numbers are separated by
// 'sep' into a float32 slice.
func Float32Slice(val, sep string) ([]float32, error) {
	s := strings.Split(val, sep)
	values := make([]float32, len(s))
	for i, v := range s {
		value, err := Float32(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// parseInt parses a signed integer the way the proto3 JSON mapping does: a
// JSON number that denotes an integer.
//
// strconv.ParseInt accepts only digits, but proto3 JSON accepts any JSON number
// that denotes an integer, so in a request body "1e2", "1.0e2" and "5.0" mean
// 100, 100 and 5. Accept those from a query or path parameter too. Conversely
// strconv.ParseInt accepts a leading plus ("+1") and leading zeroes ("010"),
// which are not JSON numbers and which protojson (and so the request body and
// the backend) reject. Reject those as well, so a value bound from a query or
// path parameter can't differ from the same value sent in the body. A value
// that is not integral ("2.1"), not a JSON number ("0x5", "1_0") or out of
// range for bitSize is still rejected.
func parseInt(val string, bitSize int) (int64, error) {
	if !isJSONNumber(val) {
		return 0, fmt.Errorf("invalid syntax %q", val)
	}
	i, err := strconv.ParseInt(val, 10, bitSize)
	if err == nil {
		return i, nil
	}
	num, ok := jsonNumberToIntString(val)
	if !ok {
		// Report the plain-digits error, which names the value the caller gave.
		return 0, err
	}
	return strconv.ParseInt(num, 10, bitSize)
}

// parseUint parses an unsigned integer the way the proto3 JSON mapping does.
// See parseInt; in addition, proto3 JSON accepts negative zero ("-0") for an
// unsigned field, which strconv.ParseUint does not.
func parseUint(val string, bitSize int) (uint64, error) {
	if !isJSONNumber(val) {
		return 0, fmt.Errorf("invalid syntax %q", val)
	}
	u, err := strconv.ParseUint(val, 10, bitSize)
	if err == nil {
		return u, nil
	}
	num, ok := jsonNumberToIntString(val)
	if !ok {
		return 0, err
	}
	return strconv.ParseUint(num, 10, bitSize)
}

// jsonNumberToIntString rewrites a JSON number that denotes an integer into
// plain decimal digits, so that strconv.ParseInt and strconv.ParseUint can
// read it. It reports false if val is not a JSON number (RFC 7159 section 6)
// or does not denote an integer.
//
// The rewrite is done on the digits rather than by way of float64 so that
// values above 2^53, where a float64 has no spare precision, are exact: a
// value out of range for the field has to fail rather than round into range.
func jsonNumberToIntString(val string) (string, bool) {
	s := val
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}

	// Integer part: a single zero, or a non-zero digit followed by any digits.
	// A leading zero contributes no digits to the result.
	var intp string
	switch {
	case s == "":
		return "", false
	case s[0] == '0':
		s = s[1:]
	case '1' <= s[0] && s[0] <= '9':
		rest, n := scanDigits(s)
		intp, s = s[:n], rest
	default:
		return "", false
	}

	// Optional fraction: a point followed by at least one digit. Trailing
	// zeroes in the fraction don't make the value non-integral ("5.0" is 5).
	var frac string
	if strings.HasPrefix(s, ".") {
		rest, n := scanDigits(s[1:])
		if n == 0 {
			return "", false
		}
		frac, s = strings.TrimRight(s[1:1+n], "0"), rest
	}

	// Optional exponent: an e or E, an optional sign and at least one digit.
	// ParseInt enforces that it is digits only and consumes the whole tail.
	var exp int
	if s != "" && (s[0] == 'e' || s[0] == 'E') {
		e, err := strconv.ParseInt(s[1:], 10, 32)
		if err != nil {
			return "", false
		}
		exp, s = int(e), ""
	}
	if s != "" {
		return "", false
	}

	// Zero, however it is spelled: "0", "-0", "0.0", "0e9".
	if intp == "" && frac == "" {
		return "0", true
	}

	var num string
	if exp >= 0 {
		// Shift the fraction digits into the integer part, padding with zeroes.
		if len(frac) > exp {
			return "", false // More fraction digits than the exponent absorbs.
		}
		// Keep the result short enough to be worth handing to strconv at all.
		const maxDigits = 20 // The largest uint64 has 20 decimal digits.
		if len(intp)+exp > maxDigits {
			return "", false
		}
		num = intp + frac + strings.Repeat("0", exp-len(frac))
	} else {
		if frac != "" {
			return "", false // Both a fraction and a negative exponent.
		}
		// Shift digits out of the integer part. The value is only an integer if
		// every digit shifted past the point is a zero.
		point := len(intp) + exp
		if point < 0 {
			return "", false
		}
		if strings.TrimRight(intp[point:], "0") != "" {
			return "", false // A non-zero digit would be shifted away.
		}
		num = intp[:point]
	}

	if neg {
		return "-" + num, true
	}
	return num, true
}

// Int64 converts the given string representation of an integer into int64.
func Int64(val string) (int64, error) {
	return parseInt(val, 64)
}

// Int64Slice converts 'val' where individual integers are separated by
// 'sep' into an int64 slice.
func Int64Slice(val, sep string) ([]int64, error) {
	s := strings.Split(val, sep)
	values := make([]int64, len(s))
	for i, v := range s {
		value, err := Int64(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Int32 converts the given string representation of an integer into int32.
func Int32(val string) (int32, error) {
	i, err := parseInt(val, 32)
	if err != nil {
		return 0, err
	}
	return int32(i), nil
}

// Int32Slice converts 'val' where individual integers are separated by
// 'sep' into an int32 slice.
func Int32Slice(val, sep string) ([]int32, error) {
	s := strings.Split(val, sep)
	values := make([]int32, len(s))
	for i, v := range s {
		value, err := Int32(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Uint64 converts the given string representation of an integer into uint64.
func Uint64(val string) (uint64, error) {
	return parseUint(val, 64)
}

// Uint64Slice converts 'val' where individual integers are separated by
// 'sep' into a uint64 slice.
func Uint64Slice(val, sep string) ([]uint64, error) {
	s := strings.Split(val, sep)
	values := make([]uint64, len(s))
	for i, v := range s {
		value, err := Uint64(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Uint32 converts the given string representation of an integer into uint32.
func Uint32(val string) (uint32, error) {
	i, err := parseUint(val, 32)
	if err != nil {
		return 0, err
	}
	return uint32(i), nil
}

// Uint32Slice converts 'val' where individual integers are separated by
// 'sep' into a uint32 slice.
func Uint32Slice(val, sep string) ([]uint32, error) {
	s := strings.Split(val, sep)
	values := make([]uint32, len(s))
	for i, v := range s {
		value, err := Uint32(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Bytes converts the given string representation of a byte sequence into a slice of bytes.
// Like the protobuf JSON mapping, it accepts standard or URL-safe base64, with or
// without padding.
func Bytes(val string) ([]byte, error) {
	enc := base64.StdEncoding
	if strings.ContainsAny(val, "-_") {
		enc = base64.URLEncoding
	}
	if len(val)%4 != 0 {
		enc = enc.WithPadding(base64.NoPadding)
	}
	return enc.DecodeString(val)
}

// BytesSlice converts 'val' where individual bytes sequences, encoded in standard or
// URL-safe base64, are separated by 'sep' into a slice of byte slices.
func BytesSlice(val, sep string) ([][]byte, error) {
	s := strings.Split(val, sep)
	values := make([][]byte, len(s))
	for i, v := range s {
		value, err := Bytes(v)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Timestamp converts the given RFC3339 formatted string into a timestamp.Timestamp.
func Timestamp(val string) (*timestamppb.Timestamp, error) {
	var r timestamppb.Timestamp
	val = strconv.Quote(strings.Trim(val, `"`))
	unmarshaler := &protojson.UnmarshalOptions{}
	if err := unmarshaler.Unmarshal([]byte(val), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Duration converts the given string into a timestamp.Duration.
func Duration(val string) (*durationpb.Duration, error) {
	var r durationpb.Duration
	val = strconv.Quote(strings.Trim(val, `"`))
	unmarshaler := &protojson.UnmarshalOptions{}
	if err := unmarshaler.Unmarshal([]byte(val), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Enum converts the given string into an int32 that should be type casted into the
// correct enum proto type.
func Enum(val string, enumValMap map[string]int32) (int32, error) {
	e, ok := enumValMap[val]
	if ok {
		return e, nil
	}

	i, err := Int32(val)
	if err != nil {
		return 0, fmt.Errorf("%s is not valid", val)
	}
	for _, v := range enumValMap {
		if v == i {
			return i, nil
		}
	}
	return 0, fmt.Errorf("%s is not valid", val)
}

// EnumSlice converts 'val' where individual enums are separated by 'sep'
// into a int32 slice. Each individual int32 should be type casted into the
// correct enum proto type.
func EnumSlice(val, sep string, enumValMap map[string]int32) ([]int32, error) {
	s := strings.Split(val, sep)
	values := make([]int32, len(s))
	for i, v := range s {
		value, err := Enum(v, enumValMap)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// OpenEnum converts the given string into an int32 that should be type casted
// into the correct enum proto type, like Enum, for an open (proto3) enum.
//
// An open enum keeps numeric values it has no name for, and protojson accepts
// them in a request body, so unlike Enum it accepts any int32 number rather
// than only the numbers in enumValMap. A name must still be one of the enum's.
func OpenEnum(val string, enumValMap map[string]int32) (int32, error) {
	if e, ok := enumValMap[val]; ok {
		return e, nil
	}
	i, err := Int32(val)
	if err != nil {
		return 0, fmt.Errorf("%s is not valid", val)
	}
	return i, nil
}

// OpenEnumSlice converts 'val' where individual enums are separated by 'sep'
// into a int32 slice, like EnumSlice, for an open (proto3) enum. See OpenEnum.
func OpenEnumSlice(val, sep string, enumValMap map[string]int32) ([]int32, error) {
	s := strings.Split(val, sep)
	values := make([]int32, len(s))
	for i, v := range s {
		value, err := OpenEnum(v, enumValMap)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// Support for google.protobuf.wrappers on top of primitive types

// StringValue well-known type support as wrapper around string type
func StringValue(val string) (*wrapperspb.StringValue, error) {
	return wrapperspb.String(val), nil
}

// FloatValue well-known type support as wrapper around float32 type
func FloatValue(val string) (*wrapperspb.FloatValue, error) {
	parsedVal, err := Float32(val)
	return wrapperspb.Float(parsedVal), err
}

// DoubleValue well-known type support as wrapper around float64 type
func DoubleValue(val string) (*wrapperspb.DoubleValue, error) {
	parsedVal, err := Float64(val)
	return wrapperspb.Double(parsedVal), err
}

// BoolValue well-known type support as wrapper around bool type
func BoolValue(val string) (*wrapperspb.BoolValue, error) {
	parsedVal, err := Bool(val)
	return wrapperspb.Bool(parsedVal), err
}

// Int32Value well-known type support as wrapper around int32 type
func Int32Value(val string) (*wrapperspb.Int32Value, error) {
	parsedVal, err := Int32(val)
	return wrapperspb.Int32(parsedVal), err
}

// UInt32Value well-known type support as wrapper around uint32 type
func UInt32Value(val string) (*wrapperspb.UInt32Value, error) {
	parsedVal, err := Uint32(val)
	return wrapperspb.UInt32(parsedVal), err
}

// Int64Value well-known type support as wrapper around int64 type
func Int64Value(val string) (*wrapperspb.Int64Value, error) {
	parsedVal, err := Int64(val)
	return wrapperspb.Int64(parsedVal), err
}

// UInt64Value well-known type support as wrapper around uint64 type
func UInt64Value(val string) (*wrapperspb.UInt64Value, error) {
	parsedVal, err := Uint64(val)
	return wrapperspb.UInt64(parsedVal), err
}

// BytesValue well-known type support as wrapper around bytes[] type
func BytesValue(val string) (*wrapperspb.BytesValue, error) {
	parsedVal, err := Bytes(val)
	return wrapperspb.Bytes(parsedVal), err
}
