package descriptor

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestGoPackageStandard(t *testing.T) {
	for _, spec := range []struct {
		pkg  GoPackage
		want bool
	}{
		{
			pkg:  GoPackage{Path: "fmt", Name: "fmt"},
			want: true,
		},
		{
			pkg:  GoPackage{Path: "encoding/json", Name: "json"},
			want: true,
		},
		{
			pkg:  GoPackage{Path: "google.golang.org/protobuf/encoding/protojson", Name: "jsonpb"},
			want: false,
		},
		{
			pkg:  GoPackage{Path: "golang.org/x/net/context", Name: "context"},
			want: false,
		},
		{
			pkg:  GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway", Name: "main"},
			want: false,
		},
		{
			pkg:  GoPackage{Path: "github.com/google/googleapis/google/api/http.pb", Name: "http_pb", Alias: "htpb"},
			want: false,
		},
	} {
		if got, want := spec.pkg.Standard(), spec.want; got != want {
			t.Errorf("%#v.Standard() = %v; want %v", spec.pkg, got, want)
		}
	}
}

func TestGoPackageString(t *testing.T) {
	for _, spec := range []struct {
		pkg  GoPackage
		want string
	}{
		{
			pkg:  GoPackage{Path: "fmt", Name: "fmt"},
			want: `"fmt"`,
		},
		{
			pkg:  GoPackage{Path: "encoding/json", Name: "json"},
			want: `"encoding/json"`,
		},
		{
			pkg:  GoPackage{Path: "google.golang.org/protobuf/encoding/protojson", Name: "jsonpb"},
			want: `"google.golang.org/protobuf/encoding/protojson"`,
		},
		{
			pkg:  GoPackage{Path: "golang.org/x/net/context", Name: "context"},
			want: `"golang.org/x/net/context"`,
		},
		{
			pkg:  GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway", Name: "main"},
			want: `"github.com/grpc-ecosystem/grpc-gateway"`,
		},
		{
			pkg:  GoPackage{Path: "github.com/google/googleapis/google/api/http.pb", Name: "http_pb", Alias: "htpb"},
			want: `htpb "github.com/google/googleapis/google/api/http.pb"`,
		},
	} {
		if got, want := spec.pkg.String(), spec.want; got != want {
			t.Errorf("%#v.String() = %q; want %q", spec.pkg, got, want)
		}
	}
}

func TestFieldPath(t *testing.T) {
	var fds []*descriptorpb.FileDescriptorProto
	for _, src := range []string{
		`
		name: 'example.proto'
		package: 'example'
		message_type <
			name: 'Nest'
			field <
				name: 'nest2_field'
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: 'Nest2'
				number: 1
			>
			field <
				name: 'terminal_field'
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				number: 2
			>
		>
		syntax: "proto3"
		`, `
		name: 'another.proto'
		package: 'example'
		message_type <
			name: 'Nest2'
			field <
				name: 'nest_field'
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: 'Nest'
				number: 1
			>
			field <
				name: 'terminal_field'
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				number: 2
			>
		>
		syntax: "proto2"
		`,
	} {
		var fd descriptorpb.FileDescriptorProto
		if err := prototext.Unmarshal([]byte(src), &fd); err != nil {
			t.Fatalf("proto.UnmarshalText(%s, &fd) failed with %v; want success", src, err)
		}
		fds = append(fds, &fd)
	}
	nest1 := &Message{
		DescriptorProto: fds[0].MessageType[0],
		Fields: []*Field{
			{FieldDescriptorProto: fds[0].MessageType[0].Field[0]},
			{FieldDescriptorProto: fds[0].MessageType[0].Field[1]},
		},
	}
	nest2 := &Message{
		DescriptorProto: fds[1].MessageType[0],
		Fields: []*Field{
			{FieldDescriptorProto: fds[1].MessageType[0].Field[0]},
			{FieldDescriptorProto: fds[1].MessageType[0].Field[1]},
		},
	}
	file1 := &File{
		FileDescriptorProto: fds[0],
		GoPkg:               GoPackage{Path: "example", Name: "example"},
		Messages:            []*Message{nest1},
	}
	file2 := &File{
		FileDescriptorProto: fds[1],
		GoPkg:               GoPackage{Path: "example", Name: "example"},
		Messages:            []*Message{nest2},
	}
	crossLinkFixture(file1)
	crossLinkFixture(file2)

	c1 := FieldPathComponent{
		Name:   "nest_field",
		Target: nest2.Fields[0],
	}
	if got, want := c1.ValueExpr(), "GetNestField()"; got != want {
		t.Errorf("c1.ValueExpr() = %q; want %q", got, want)
	}
	if got, want := c1.AssignableExpr(), "NestField"; got != want {
		t.Errorf("c1.AssignableExpr() = %q; want %q", got, want)
	}

	c2 := FieldPathComponent{
		Name:   "nest2_field",
		Target: nest1.Fields[0],
	}
	if got, want := c2.ValueExpr(), "Nest2Field"; got != want {
		t.Errorf("c2.ValueExpr() = %q; want %q", got, want)
	}
	if got, want := c2.ValueExpr(), "Nest2Field"; got != want {
		t.Errorf("c2.ValueExpr() = %q; want %q", got, want)
	}

	fp := FieldPath{
		c1, c2, c1, FieldPathComponent{
			Name:   "terminal_field",
			Target: nest1.Fields[1],
		},
	}
	if got, want := fp.AssignableExpr("resp", "example"), "resp.GetNestField().Nest2Field.GetNestField().TerminalField"; got != want {
		t.Errorf("fp.AssignableExpr(%q) = %q; want %q", "resp", got, want)
	}

	fp2 := FieldPath{
		c2, c1, c2, FieldPathComponent{
			Name:   "terminal_field",
			Target: nest2.Fields[1],
		},
	}
	if got, want := fp2.AssignableExpr("resp", "example"), "resp.Nest2Field.GetNestField().Nest2Field.TerminalField"; got != want {
		t.Errorf("fp2.AssignableExpr(%q) = %q; want %q", "resp", got, want)
	}

	var fpEmpty FieldPath
	if got, want := fpEmpty.AssignableExpr("resp", "example"), "resp"; got != want {
		t.Errorf("fpEmpty.AssignableExpr(%q) = %q; want %q", "resp", got, want)
	}
}

func TestFieldPathAssignableExprPrepInitializesIntermediateMessage(t *testing.T) {
	file := &File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Syntax: proto.String("proto3"),
		},
		GoPkg: GoPackage{Path: "example", Name: "example"},
	}

	executionInput := &Message{
		File: file,
		DescriptorProto: &descriptorpb.DescriptorProto{
			Name: proto.String("ExecutionInput"),
			OneofDecl: []*descriptorpb.OneofDescriptorProto{
				{Name: proto.String("input")},
			},
		},
	}
	inputValueField := &Field{
		Message: executionInput,
		FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{
			Name:       proto.String("input_value"),
			Number:     proto.Int32(2),
			Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:       descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName:   proto.String(".google.protobuf.Value"),
			OneofIndex: proto.Int32(0),
		},
	}
	executionInput.Fields = []*Field{inputValueField}

	request := &Message{
		File: file,
		DescriptorProto: &descriptorpb.DescriptorProto{
			Name: proto.String("StartExecutionRequest"),
		},
	}
	inputField := &Field{
		Message: request,
		FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{
			Name:     proto.String("input"),
			Number:   proto.Int32(3),
			Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
			TypeName: proto.String(".example.ExecutionInput"),
		},
	}
	request.Fields = []*Field{inputField}
	file.Messages = []*Message{request, executionInput}

	fieldPath := FieldPath{
		{Name: "input", Target: inputField},
		{Name: "input_value", Target: inputValueField},
	}

	got := fieldPath.AssignableExprPrep("protoReq", "example")
	parentInit := "if protoReq.Input == nil"
	oneofInit := "if protoReq.Input.Input == nil"
	if !strings.Contains(got, parentInit) {
		t.Fatalf("AssignableExprPrep missing parent message initialization %q in:\n%s", parentInit, got)
	}
	if !strings.Contains(got, "protoReq.Input = &ExecutionInput{}") {
		t.Fatalf("AssignableExprPrep missing parent message allocation in:\n%s", got)
	}
	if !strings.Contains(got, oneofInit) {
		t.Fatalf("AssignableExprPrep missing oneof initialization %q in:\n%s", oneofInit, got)
	}
	if strings.Index(got, parentInit) > strings.Index(got, oneofInit) {
		t.Fatalf("parent message initialization must precede oneof initialization; got:\n%s", got)
	}
}

func TestFieldPathOpaqueSetterExpr(t *testing.T) {
	tcs := map[string]struct {
		fieldPath FieldPath
		msgExpr   string
		want      string
	}{
		"top-level field": {
			fieldPath: FieldPath{{Name: "data"}},
			msgExpr:   "req",
			want:      "req.SetData",
		},
		"nested field": {
			fieldPath: FieldPath{{Name: "key"}, {Name: "date_type"}},
			msgExpr:   "req",
			want:      "req.GetKey().SetDateType",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			if got := tc.fieldPath.OpaqueSetterExpr(tc.msgExpr); got != tc.want {
				t.Fatalf("OpaqueSetterExpr(%q) = %q; want %q", tc.msgExpr, got, tc.want)
			}
		})
	}
}

func TestFieldPathGetterExpr(t *testing.T) {
	oneofMember := &Field{FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{OneofIndex: proto.Int32(0)}}
	optional := &Field{FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{OneofIndex: proto.Int32(0), Proto3Optional: proto.Bool(true)}}
	plain := &Field{FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{}}

	tcs := map[string]struct {
		fieldPath FieldPath
		want      string
		hasOneof  bool
	}{
		"top-level field": {
			fieldPath: FieldPath{{Name: "data", Target: plain}},
			want:      "resp.GetData()",
		},
		"oneof member": {
			fieldPath: FieldPath{{Name: "text_value", Target: oneofMember}},
			want:      "resp.GetTextValue()",
			hasOneof:  true,
		},
		"nested oneof member": {
			fieldPath: FieldPath{{Name: "result", Target: plain}, {Name: "error", Target: oneofMember}},
			want:      "resp.GetResult().GetError()",
			hasOneof:  true,
		},
		"proto3 optional": {
			fieldPath: FieldPath{{Name: "count", Target: optional}},
			want:      "resp.GetCount()",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			if got := tc.fieldPath.GetterExpr("resp"); got != tc.want {
				t.Errorf("GetterExpr(%q) = %q; want %q", "resp", got, tc.want)
			}
			if got := tc.fieldPath.HasOneofMember(); got != tc.hasOneof {
				t.Errorf("HasOneofMember() = %t; want %t", got, tc.hasOneof)
			}
		})
	}
}

func TestGoType(t *testing.T) {
	src := `
		name: 'example.proto'
		package: 'example'
		message_type <
			name: 'Message'
			field <
				name: 'field'
				type: TYPE_STRING
				number: 1
			>
		>,
		enum_type <
			name: 'EnumName'
		>,
	`

	var fd descriptorpb.FileDescriptorProto
	if err := prototext.Unmarshal([]byte(src), &fd); err != nil {
		t.Fatalf("proto.UnmarshalText(%s, &fd) failed with %v; want success", src, err)
	}

	msg := &Message{
		DescriptorProto: fd.MessageType[0],
		Fields: []*Field{
			{FieldDescriptorProto: fd.MessageType[0].Field[0]},
		},
	}
	enum := &Enum{
		EnumDescriptorProto: fd.EnumType[0],
	}
	underscoreMsgDesc := &descriptorpb.DescriptorProto{
		Name: proto.String("create_book"),
	}
	fd.MessageType = append(fd.MessageType, underscoreMsgDesc)
	underscoreEnumDesc := &descriptorpb.EnumDescriptorProto{
		Name: proto.String("status_enum"),
	}
	fd.EnumType = append(fd.EnumType, underscoreEnumDesc)
	underscoreMsg := &Message{
		DescriptorProto: underscoreMsgDesc,
	}
	underscoreEnum := &Enum{
		EnumDescriptorProto: underscoreEnumDesc,
	}
	file := &File{
		FileDescriptorProto: &fd,
		GoPkg:               GoPackage{Path: "example", Name: "example"},
		Messages:            []*Message{msg, underscoreMsg},
		Enums:               []*Enum{enum, underscoreEnum},
	}
	crossLinkFixture(file)

	if got, want := msg.GoType("example"), "Message"; got != want {
		t.Errorf("msg.GoType() = %q; want %q", got, want)
	}
	if got, want := msg.GoType("extPackage"), "example.Message"; got != want {
		t.Errorf("msg.GoType() = %q; want %q", got, want)
	}
	msg.ForcePrefixedName = true
	if got, want := msg.GoType("example"), "example.Message"; got != want {
		t.Errorf("msg.GoType() = %q; want %q", got, want)
	}

	if got, want := enum.GoType("example"), "EnumName"; got != want {
		t.Errorf("enum.GoType() = %q; want %q", got, want)
	}
	if got, want := enum.GoType("extPackage"), "example.EnumName"; got != want {
		t.Errorf("enum.GoType() = %q; want %q", got, want)
	}
	enum.ForcePrefixedName = true
	if got, want := enum.GoType("example"), "example.EnumName"; got != want {
		t.Errorf("enum.GoType() = %q; want %q", got, want)
	}

	if got, want := underscoreMsg.GoType("example"), "CreateBook"; got != want {
		t.Errorf("underscoreMsg.GoType() = %q; want %q", got, want)
	}
	if got, want := underscoreMsg.GoType("extPackage"), "example.CreateBook"; got != want {
		t.Errorf("underscoreMsg.GoType() with ext package = %q; want %q", got, want)
	}
	if got, want := underscoreEnum.GoType("example"), "StatusEnum"; got != want {
		t.Errorf("underscoreEnum.GoType() = %q; want %q", got, want)
	}
	if got, want := underscoreEnum.GoType("extPackage"), "example.StatusEnum"; got != want {
		t.Errorf("underscoreEnum.GoType() with ext package = %q; want %q", got, want)
	}

	for _, tt := range []struct {
		outers []string
		name   string
		want   string
	}{
		{outers: []string{"Message"}, name: "Nested", want: "Message_Nested"},
		{outers: []string{"Message"}, name: "nested_type", want: "MessageNestedType"},
		{outers: []string{"Message"}, name: "_nested", want: "Message_XNested"},
		{outers: []string{"Message", "nested"}, name: "Inner", want: "MessageNested_Inner"},
	} {
		nestedMsg := &Message{
			DescriptorProto: &descriptorpb.DescriptorProto{Name: proto.String(tt.name)},
			File:            file,
			Outers:          tt.outers,
		}
		if got := nestedMsg.GoType("example"); got != tt.want {
			t.Errorf("nestedMsg.GoType() = %q; want %q", got, tt.want)
		}
	}
}

// TestParameterConvertFuncExprPresence checks the converters picked for enum
// and bytes path parameters of fields with explicit presence. Each one must
// exist in the runtime package, or the generated handler does not compile.
func TestParameterConvertFuncExprPresence(t *testing.T) {
	for _, spec := range []struct {
		name           string
		syntax         string
		typ            descriptorpb.FieldDescriptorProto_Type
		proto3Optional bool
		oneof          bool
		want           string
	}{
		{name: "proto2 enum", syntax: "proto2", typ: descriptorpb.FieldDescriptorProto_TYPE_ENUM, want: "runtime.Enum"},
		{name: "proto2 bytes", syntax: "proto2", typ: descriptorpb.FieldDescriptorProto_TYPE_BYTES, want: "runtime.Bytes"},
		{name: "proto3 optional enum", syntax: "proto3", typ: descriptorpb.FieldDescriptorProto_TYPE_ENUM, proto3Optional: true, want: "runtime.Enum"},
		{name: "proto3 optional bytes", syntax: "proto3", typ: descriptorpb.FieldDescriptorProto_TYPE_BYTES, proto3Optional: true, want: "runtime.Bytes"},
		{name: "proto3 optional string", syntax: "proto3", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING, proto3Optional: true, want: "runtime.StringP"},
		{name: "proto2 oneof string", syntax: "proto2", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING, oneof: true, want: "runtime.String"},
		{name: "proto2 oneof int64", syntax: "proto2", typ: descriptorpb.FieldDescriptorProto_TYPE_INT64, oneof: true, want: "runtime.Int64"},
	} {
		t.Run(spec.name, func(t *testing.T) {
			file := &File{FileDescriptorProto: &descriptorpb.FileDescriptorProto{Syntax: proto.String(spec.syntax)}}
			msg := &Message{File: file, DescriptorProto: &descriptorpb.DescriptorProto{Name: proto.String("Request")}}
			field := &Field{
				Message: msg,
				FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{
					Name:           proto.String("value"),
					Label:          descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:           spec.typ.Enum(),
					Proto3Optional: proto.Bool(spec.proto3Optional),
				},
			}
			if spec.oneof {
				field.OneofIndex = proto.Int32(0)
			}
			param := Parameter{
				FieldPath: FieldPath{{Name: "value", Target: field}},
				Target:    field,
			}
			got, err := param.ConvertFuncExpr()
			if err != nil {
				t.Fatalf("param.ConvertFuncExpr() failed with %v; want success", err)
			}
			if got != spec.want {
				t.Errorf("param.ConvertFuncExpr() = %q; want %q", got, spec.want)
			}
		})
	}
}

// TestParameterOpaqueConvertFuncExpr checks that OpaqueConvertFuncExpr always
// selects value-returning scalar converters for proto2 and proto3 optional
// fields (matching opaque setter signatures) while preserving slice and
// well-known-type converters.
func TestParameterOpaqueConvertFuncExpr(t *testing.T) {
	for _, spec := range []struct {
		name           string
		syntax         string
		label          descriptorpb.FieldDescriptorProto_Label
		typ            descriptorpb.FieldDescriptorProto_Type
		typeName       string
		proto3Optional bool
		want           string
	}{
		{name: "proto3 optional string", syntax: "proto3", label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, typ: descriptorpb.FieldDescriptorProto_TYPE_STRING, proto3Optional: true, want: "runtime.String"},
		{name: "proto3 optional int32", syntax: "proto3", label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, typ: descriptorpb.FieldDescriptorProto_TYPE_INT32, proto3Optional: true, want: "runtime.Int32"},
		{name: "proto3 optional bytes", syntax: "proto3", label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, typ: descriptorpb.FieldDescriptorProto_TYPE_BYTES, proto3Optional: true, want: "runtime.Bytes"},
		{name: "proto2 string", syntax: "proto2", label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, typ: descriptorpb.FieldDescriptorProto_TYPE_STRING, want: "runtime.String"},
		{name: "proto2 int64", syntax: "proto2", label: descriptorpb.FieldDescriptorProto_LABEL_REQUIRED, typ: descriptorpb.FieldDescriptorProto_TYPE_INT64, want: "runtime.Int64"},
		{name: "proto2 repeated string", syntax: "proto2", label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED, typ: descriptorpb.FieldDescriptorProto_TYPE_STRING, want: "runtime.StringSlice"},
		{name: "proto2 repeated bytes", syntax: "proto2", label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED, typ: descriptorpb.FieldDescriptorProto_TYPE_BYTES, want: "runtime.BytesSlice"},
		{name: "proto3 optional well-known type", syntax: "proto3", label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, typ: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, typeName: ".google.protobuf.Timestamp", proto3Optional: true, want: "runtime.Timestamp"},
	} {
		t.Run(spec.name, func(t *testing.T) {
			file := &File{FileDescriptorProto: &descriptorpb.FileDescriptorProto{Syntax: proto.String(spec.syntax)}}
			msg := &Message{File: file, DescriptorProto: &descriptorpb.DescriptorProto{Name: proto.String("Request")}}
			fdp := &descriptorpb.FieldDescriptorProto{
				Name:           proto.String("value"),
				Label:          spec.label.Enum(),
				Type:           spec.typ.Enum(),
				Proto3Optional: proto.Bool(spec.proto3Optional),
			}
			if spec.typeName != "" {
				fdp.TypeName = proto.String(spec.typeName)
			}
			field := &Field{
				Message:              msg,
				FieldDescriptorProto: fdp,
			}
			param := Parameter{
				FieldPath: FieldPath{{Name: "value", Target: field}},
				Target:    field,
			}
			got, err := param.OpaqueConvertFuncExpr()
			if err != nil {
				t.Fatalf("param.OpaqueConvertFuncExpr() failed with %v; want success", err)
			}
			if got != spec.want {
				t.Errorf("param.OpaqueConvertFuncExpr() = %q; want %q", got, spec.want)
			}
		})
	}
}

func TestFieldPathAssignableExprPrepOneofMismatchError(t *testing.T) {
	file := &File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Syntax: proto.String("proto3"),
		},
		GoPkg: GoPackage{Path: "example", Name: "example"},
	}
	msg := &Message{
		File: file,
		DescriptorProto: &descriptorpb.DescriptorProto{
			Name: proto.String("SimpleMessage"),
			OneofDecl: []*descriptorpb.OneofDescriptorProto{
				{Name: proto.String("code")},
			},
		},
	}
	langField := &Field{
		Message: msg,
		FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{
			Name:       proto.String("lang"),
			Number:     proto.Int32(1),
			Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			OneofIndex: proto.Int32(0),
		},
	}
	msg.Fields = []*Field{langField}
	file.Messages = []*Message{msg}

	fieldPath := FieldPath{{Name: "lang", Target: langField}}
	got := fieldPath.AssignableExprPrep("protoReq", "example")

	// The generated code reports the type the oneof is already set to, e.g.
	// by a body that set another member, when it doesn't match the field
	// being assigned. Format the message the way the generated code does.
	m := regexp.MustCompile(`status\.Errorf\(codes\.InvalidArgument, ("[^"]*"),\s*protoReq\.Code\)`).FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("AssignableExprPrep missing oneof type mismatch error in:\n%s", got)
	}
	format, err := strconv.Unquote(m[1])
	if err != nil {
		t.Fatalf("strconv.Unquote(%s) failed: %v", m[1], err)
	}
	type SimpleMessage_LineNum struct{ LineNum int64 }
	msgText := fmt.Sprintf(format, &SimpleMessage_LineNum{LineNum: 3})
	if want := "expect type: *SimpleMessage_Lang, but: *descriptor.SimpleMessage_LineNum"; msgText != want {
		t.Errorf("oneof type mismatch error = %q; want %q", msgText, want)
	}
}

func TestFieldPathAssignableExprNestedOneofStandalone(t *testing.T) {
	msg := &Message{
		File: &File{
			FileDescriptorProto: &descriptorpb.FileDescriptorProto{},
			GoPkg:               GoPackage{Path: "example", Name: "example_pb", Alias: "extExamplePb"},
		},
		Outers: []string{"Order"},
		DescriptorProto: &descriptorpb.DescriptorProto{
			Name:      proto.String("Sub"),
			OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("code")}},
		},
		ForcePrefixedName: true,
	}
	field := &Field{
		Message: msg,
		FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{
			Name:       proto.String("id"),
			Number:     proto.Int32(1),
			Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			OneofIndex: proto.Int32(0),
		},
		ForcePrefixedName: true,
	}
	fieldPath := FieldPath{{Name: "id", Target: field}}

	if got, want := fieldPath.AssignableExpr("protoReq", "example"), "protoReq.Code.(*extExamplePb.Order_Sub_Id).Id"; got != want {
		t.Errorf("AssignableExpr() = %q; want %q", got, want)
	}
	if got, want := fieldPath.AssignableExprPrep("protoReq", "example"), "protoReq.Code =&extExamplePb.Order_Sub_Id{}"; !strings.Contains(got, want) {
		t.Errorf("AssignableExprPrep() = %q; want it to contain %q", got, want)
	}
}
