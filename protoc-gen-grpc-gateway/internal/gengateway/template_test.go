package gengateway

import (
	"go/format"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/httprule"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/pluginpb"
)

func crossLinkFixture(f *descriptor.File) *descriptor.File {
	for _, m := range f.Messages {
		m.File = f
	}
	for _, svc := range f.Services {
		svc.File = f
		for _, m := range svc.Methods {
			m.Service = svc
			for _, b := range m.Bindings {
				b.Method = m
				for _, param := range b.PathParams {
					param.Method = m
				}
			}
		}
	}
	return f
}

func compilePath(t *testing.T, path string) httprule.Template {
	parsed, err := httprule.Parse(path)
	if err != nil {
		t.Fatalf("httprule.Parse(%q) failed with %v; want success", path, err)
	}
	return parsed.Compile()
}

func TestApplyTemplateHeader(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Example"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	msg := &descriptor.Message{
		DescriptorProto: msgdesc,
	}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			Dependency:  []string{"a.example/b/c.proto", "a.example/d/e.proto"},
			MessageType: []*descriptorpb.DescriptorProto{msgdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "GET",
								Body:       &descriptor.Body{FieldPath: nil},
							},
						},
					},
				},
			},
		},
	}
	got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Errorf("applyTemplate(%#v) failed with %v; want success", file, err)
		return
	}
	if want := "package example_pb\n"; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `grpclog.Errorf("Failed`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `mux.Handle(http.MethodGet,`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
}

func TestApplyTemplateCustomMethod(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Lock"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	msg := &descriptor.Message{
		DescriptorProto: msgdesc,
	}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{msgdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "LOCK",
								PathTmpl:   compilePath(t, "/v1/example:lock"),
							},
						},
					},
				},
			},
		},
	}
	got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Fatalf("applyTemplate(%#v) failed with %v; want success", file, err)
	}
	// Both the client and the server registration functions handle the binding.
	if want := `mux.Handle("LOCK",`; strings.Count(got, want) != 2 {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s twice", file, got, want)
	}
	if _, err := format.Source([]byte(got)); err != nil {
		t.Errorf("format.Source(applyTemplate(%#v)) failed with %v; want success", file, err)
	}
}

func TestApplyTemplateRPCMethodName(t *testing.T) {
	for _, spec := range []struct {
		pkg  string
		want string
	}{
		{pkg: "example.v1", want: "/example.v1.ExampleService/Echo"},
		{pkg: "", want: "/ExampleService/Echo"},
	} {
		t.Run(spec.want, func(t *testing.T) {
			msgdesc := &descriptorpb.DescriptorProto{
				Name: proto.String("ExampleMessage"),
			}
			meth := &descriptorpb.MethodDescriptorProto{
				Name:       proto.String("Echo"),
				InputType:  proto.String("ExampleMessage"),
				OutputType: proto.String("ExampleMessage"),
			}
			svc := &descriptorpb.ServiceDescriptorProto{
				Name:   proto.String("ExampleService"),
				Method: []*descriptorpb.MethodDescriptorProto{meth},
			}
			msg := &descriptor.Message{
				DescriptorProto: msgdesc,
			}
			file := descriptor.File{
				FileDescriptorProto: &descriptorpb.FileDescriptorProto{
					Name:        proto.String("example.proto"),
					MessageType: []*descriptorpb.DescriptorProto{msgdesc},
					Service:     []*descriptorpb.ServiceDescriptorProto{svc},
				},
				GoPkg: descriptor.GoPackage{
					Path: "example.com/path/to/example/example.pb",
					Name: "example_pb",
				},
				Messages: []*descriptor.Message{msg},
				Services: []*descriptor.Service{
					{
						ServiceDescriptorProto: svc,
						Methods: []*descriptor.Method{
							{
								MethodDescriptorProto: meth,
								RequestType:           msg,
								ResponseType:          msg,
								Bindings: []*descriptor.Binding{
									{
										HTTPMethod: "POST",
										PathTmpl:   compilePath(t, "/v1/echo"),
										Body:       &descriptor.Body{FieldPath: nil},
									},
								},
							},
						},
					},
				},
			}
			if spec.pkg != "" {
				file.Package = proto.String(spec.pkg)
			}
			got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler"}, descriptor.NewRegistry())
			if err != nil {
				t.Fatalf("applyTemplate(%#v) failed with %v; want success", file, err)
			}
			for _, fn := range []string{"runtime.AnnotateIncomingContext", "runtime.AnnotateContext"} {
				if want := fn + `(ctx, mux, req, "` + spec.want + `"`; !strings.Contains(got, want) {
					t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
				}
			}
		})
	}
}

func TestApplyTemplateNestedResponseBody(t *testing.T) {
	reqdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleRequest"),
	}
	fieldDesc := &descriptorpb.FieldDescriptorProto{
		Name:   proto.String("name"),
		Number: proto.Int32(1),
		Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
	}
	respdesc := &descriptorpb.DescriptorProto{
		Name:  proto.String("Inner"),
		Field: []*descriptorpb.FieldDescriptorProto{fieldDesc},
	}
	outerdesc := &descriptorpb.DescriptorProto{
		Name:       proto.String("Outer"),
		NestedType: []*descriptorpb.DescriptorProto{respdesc},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Example"),
		InputType:  proto.String("ExampleRequest"),
		OutputType: proto.String("Outer.Inner"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	req := &descriptor.Message{
		DescriptorProto: reqdesc,
	}
	resp := &descriptor.Message{
		DescriptorProto: respdesc,
		Outers:          []string{"Outer"},
	}
	field := &descriptor.Field{
		Message:              resp,
		FieldDescriptorProto: fieldDesc,
	}
	resp.Fields = []*descriptor.Field{field}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{reqdesc, outerdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{req, resp},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth,
						RequestType:           req,
						ResponseType:          resp,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "GET",
								PathTmpl:   compilePath(t, "/v1/example"),
								ResponseBody: &descriptor.Body{
									FieldPath: descriptor.FieldPath{
										{
											Name:   "name",
											Target: field,
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Fatalf("applyTemplate(%#v) failed with %v; want success", file, err)
	}
	// The embedded *Outer_Inner field is named Outer_Inner, not Inner.
	if want := "response := m.Outer_Inner\n"; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
}

func TestApplyTemplateOneofMemberResponseBody(t *testing.T) {
	reqdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleRequest"),
	}
	fieldDesc := &descriptorpb.FieldDescriptorProto{
		Name:       proto.String("text"),
		Number:     proto.Int32(1),
		Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:       descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		OneofIndex: proto.Int32(0),
	}
	respdesc := &descriptorpb.DescriptorProto{
		Name:      proto.String("ExampleResponse"),
		Field:     []*descriptorpb.FieldDescriptorProto{fieldDesc},
		OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("result")}},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Example"),
		InputType:  proto.String("ExampleRequest"),
		OutputType: proto.String("ExampleResponse"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	req := &descriptor.Message{
		DescriptorProto: reqdesc,
	}
	resp := &descriptor.Message{
		DescriptorProto: respdesc,
	}
	field := &descriptor.Field{
		Message:              resp,
		FieldDescriptorProto: fieldDesc,
	}
	resp.Fields = []*descriptor.Field{field}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{reqdesc, respdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{req, resp},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth,
						RequestType:           req,
						ResponseType:          resp,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "GET",
								PathTmpl:   compilePath(t, "/v1/example"),
								ResponseBody: &descriptor.Body{
									FieldPath: descriptor.FieldPath{
										{
											Name:   "text",
											Target: field,
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Fatalf("applyTemplate(%#v) failed with %v; want success", file, err)
	}
	// A type assertion on the oneof would panic when another member is set.
	if want := "return response.GetText()\n"; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if notWant := "response.Result.("; strings.Contains(got, notWant) {
		t.Errorf("applyTemplate(%#v) = %s; want not to contain %s", file, got, notWant)
	}
}

func TestApplyTemplateRequestWithoutClientStreaming(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:     proto.String("nested"),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String("NestedMessage"),
				Number:   proto.Int32(1),
			},
		},
	}
	nesteddesc := &descriptorpb.DescriptorProto{
		Name: proto.String("NestedMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:   proto.String("int32"),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
				Number: proto.Int32(1),
			},
			{
				Name:   proto.String("bool"),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				Number: proto.Int32(2),
			},
		},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:            proto.String("Echo"),
		InputType:       proto.String("ExampleMessage"),
		OutputType:      proto.String("ExampleMessage"),
		ClientStreaming: proto.Bool(false),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	for _, spec := range []struct {
		serverStreaming bool
		sigWant         string
	}{
		{
			serverStreaming: false,
			sigWant:         `func request_ExampleService_Echo_0(ctx context.Context, marshaler runtime.Marshaler, client ExampleServiceClient, req *http.Request, pathParams map[string]string) (proto.Message, runtime.ServerMetadata, error) {`,
		},
		{
			serverStreaming: true,
			sigWant:         `func request_ExampleService_Echo_0(ctx context.Context, marshaler runtime.Marshaler, client ExampleServiceClient, req *http.Request, pathParams map[string]string) (ExampleService_EchoClient, runtime.ServerMetadata, error) {`,
		},
	} {
		meth.ServerStreaming = proto.Bool(spec.serverStreaming)

		msg := &descriptor.Message{
			DescriptorProto: msgdesc,
		}
		nested := &descriptor.Message{
			DescriptorProto: nesteddesc,
		}

		nestedField := &descriptor.Field{
			Message:              msg,
			FieldDescriptorProto: msg.GetField()[0],
		}
		intField := &descriptor.Field{
			Message:              nested,
			FieldDescriptorProto: nested.GetField()[0],
		}
		boolField := &descriptor.Field{
			Message:              nested,
			FieldDescriptorProto: nested.GetField()[1],
		}
		file := descriptor.File{
			FileDescriptorProto: &descriptorpb.FileDescriptorProto{
				Name:        proto.String("example.proto"),
				Package:     proto.String("example"),
				MessageType: []*descriptorpb.DescriptorProto{msgdesc, nesteddesc},
				Service:     []*descriptorpb.ServiceDescriptorProto{svc},
			},
			GoPkg: descriptor.GoPackage{
				Path: "example.com/path/to/example/example.pb",
				Name: "example_pb",
			},
			Messages: []*descriptor.Message{msg, nested},
			Services: []*descriptor.Service{
				{
					ServiceDescriptorProto: svc,
					Methods: []*descriptor.Method{
						{
							MethodDescriptorProto: meth,
							RequestType:           msg,
							ResponseType:          msg,
							Bindings: []*descriptor.Binding{
								{
									HTTPMethod: "POST",
									PathTmpl: httprule.Template{
										Version:  1,
										OpCodes:  []int{0, 0},
										Template: "/v1",
									},
									PathParams: []descriptor.Parameter{
										{
											FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
												{
													Name:   "nested",
													Target: nestedField,
												},
												{
													Name:   "int32",
													Target: intField,
												},
											}),
											Target: intField,
										},
									},
									Body: &descriptor.Body{
										FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
											{
												Name:   "nested",
												Target: nestedField,
											},
											{
												Name:   "bool",
												Target: boolField,
											},
										}),
									},
								},
							},
						},
					},
				},
			},
		}
		got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
		if err != nil {
			t.Errorf("applyTemplate(%#v) failed with %v; want success", file, err)
			return
		}
		if want := spec.sigWant; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `dec := marshaler.NewDecoder(req.Body)`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `dec.Decode(&protoReq.GetNested().Bool)`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `if _, err := td.Token(); !errors.Is(err, io.EOF) {`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `val, ok := pathParams["nested.int32"]`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `protoReq.GetNested().Int32, err = runtime.Int32P(val)`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `func RegisterExampleServiceHandler(ctx context.Context, mux *runtime.ServeMux, conn *grpc.ClientConn) error {`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `pattern_ExampleService_Echo_0 = runtime.MustPattern(runtime.NewPattern(1, []int{0, 0}, []string(nil), ""))`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `annotatedContext, err := runtime.AnnotateContext(ctx, mux, req, "/example.ExampleService/Echo", runtime.WithHTTPPathPattern("/v1"))`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `grpclog.Errorf("Failed`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `mux.Handle(http.MethodPost,`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
	}
}

func TestApplyTemplateOpaquePathParams(t *testing.T) {
	enumDesc := &descriptorpb.EnumDescriptorProto{
		Name: proto.String("Color"),
		Value: []*descriptorpb.EnumValueDescriptorProto{
			{
				Name:   proto.String("COLOR_UNSPECIFIED"),
				Number: proto.Int32(0),
			},
			{
				Name:   proto.String("COLOR_RED"),
				Number: proto.Int32(1),
			},
		},
	}

	baseField := &descriptorpb.FieldDescriptorProto{
		Name:   proto.String("kind"),
		Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		Number: proto.Int32(1),
	}
	enumField := proto.Clone(baseField).(*descriptorpb.FieldDescriptorProto)
	enumField.Type = descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum()
	enumField.TypeName = proto.String(".example.Color")

	oneofField := proto.Clone(baseField).(*descriptorpb.FieldDescriptorProto)
	oneofField.OneofIndex = proto.Int32(0)

	proto3OptionalField := proto.Clone(baseField).(*descriptorpb.FieldDescriptorProto)
	proto3OptionalField.OneofIndex = proto.Int32(0)
	proto3OptionalField.Proto3Optional = proto.Bool(true)

	proto2IntField := proto.Clone(baseField).(*descriptorpb.FieldDescriptorProto)
	proto2IntField.Type = descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()

	tcs := map[string]struct {
		syntax     string
		field      *descriptorpb.FieldDescriptorProto
		enumDesc   *descriptorpb.EnumDescriptorProto
		httpMethod string
		expect     []string
		notExpect  string
	}{
		"oneof scalar GET": {
			field:      oneofField,
			httpMethod: "GET",
			expect:     []string{"protoReq.SetKind(convertedKind)"},
			notExpect:  "protoReq.Kind",
		},
		"scalar GET": {
			field:      baseField,
			httpMethod: "GET",
			expect:     []string{"protoReq.SetKind(convertedKind)"},
		},
		"proto3 optional scalar GET": {
			field:      proto3OptionalField,
			httpMethod: "GET",
			expect: []string{
				"convertedKind, err := runtime.String(val)",
				"protoReq.SetKind(convertedKind)",
			},
			notExpect: "runtime.StringP",
		},
		"proto2 scalar GET": {
			syntax:     "proto2",
			field:      proto2IntField,
			httpMethod: "GET",
			expect: []string{
				"convertedKind, err := runtime.Int32(val)",
				"protoReq.SetKind(convertedKind)",
			},
			notExpect: "runtime.Int32P",
		},
		"enum PATCH": {
			field:      enumField,
			enumDesc:   enumDesc,
			httpMethod: "PATCH",
			expect:     []string{"protoReq.SetKind(Color(e))"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			syntax := tc.syntax
			if syntax == "" {
				syntax = "proto3"
			}
			msgdesc := &descriptorpb.DescriptorProto{
				Name: proto.String("ExampleMessage"),
				Field: []*descriptorpb.FieldDescriptorProto{
					proto.Clone(tc.field).(*descriptorpb.FieldDescriptorProto),
				},
			}
			if tc.field.OneofIndex != nil {
				msgdesc.OneofDecl = []*descriptorpb.OneofDescriptorProto{{Name: proto.String("kind_oneof")}}
			}
			if tc.enumDesc != nil {
				msgdesc.EnumType = []*descriptorpb.EnumDescriptorProto{proto.Clone(tc.enumDesc).(*descriptorpb.EnumDescriptorProto)}
			}

			fileDesc := &descriptorpb.FileDescriptorProto{
				Name:        proto.String("example.proto"),
				Package:     proto.String("example"),
				Syntax:      proto.String(syntax),
				MessageType: []*descriptorpb.DescriptorProto{msgdesc},
				Options: &descriptorpb.FileOptions{
					GoPackage: proto.String("example.com/path/to/example/example.pb;example_pb"),
				},
			}
			if tc.enumDesc != nil {
				fileDesc.EnumType = []*descriptorpb.EnumDescriptorProto{proto.Clone(tc.enumDesc).(*descriptorpb.EnumDescriptorProto)}
			}

			meth := &descriptorpb.MethodDescriptorProto{
				Name:       proto.String("DoThing"),
				InputType:  proto.String("ExampleMessage"),
				OutputType: proto.String("ExampleMessage"),
			}
			svc := &descriptorpb.ServiceDescriptorProto{
				Name:   proto.String("ExampleService"),
				Method: []*descriptorpb.MethodDescriptorProto{meth},
			}

			msg := &descriptor.Message{
				DescriptorProto: msgdesc,
			}
			field := &descriptor.Field{
				Message:              msg,
				FieldDescriptorProto: msgdesc.Field[0],
			}
			msg.Fields = []*descriptor.Field{field}

			file := descriptor.File{
				FileDescriptorProto: fileDesc,
				GoPkg: descriptor.GoPackage{
					Path: "example.com/path/to/example/example.pb",
					Name: "example_pb",
				},
				Messages: []*descriptor.Message{msg},
				Services: []*descriptor.Service{
					{
						ServiceDescriptorProto: svc,
						Methods: []*descriptor.Method{
							{
								MethodDescriptorProto: meth,
								RequestType:           msg,
								ResponseType:          msg,
								Bindings: []*descriptor.Binding{
									{
										HTTPMethod: tc.httpMethod,
										PathTmpl:   compilePath(t, "/v1/{kind}"),
										PathParams: []descriptor.Parameter{
											{
												FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
													{
														Name:   "kind",
														Target: field,
													},
												}),
												Target: field,
											},
										},
									},
								},
							},
						},
					},
				},
			}

			reg := descriptor.NewRegistry()
			req := &pluginpb.CodeGeneratorRequest{
				FileToGenerate: []string{"example.proto"},
				ProtoFile:      []*descriptorpb.FileDescriptorProto{fileDesc},
			}
			if err := reg.Load(req); err != nil {
				t.Fatalf("registry load failed: %v", err)
			}

			cloned := crossLinkFixture(&file)
			cloned.Services[0].Methods[0].Bindings[0].PathParams[0].Method = cloned.Services[0].Methods[0]

			got, err := applyTemplate(param{
				File:               cloned,
				RegisterFuncSuffix: "Handler",
				AllowPatchFeature:  true,
				UseOpaqueAPI:       true,
			}, reg)
			if err != nil {
				t.Fatalf("applyTemplate failed: %v", err)
			}

			for _, want := range tc.expect {
				if n := strings.Count(got, want); n != 2 {
					t.Fatalf("generated code contains %q %d times (want 2, for client and local handlers): %s", want, n, got)
				}
			}
			if tc.notExpect != "" && strings.Contains(got, tc.notExpect) {
				t.Fatalf("generated code unexpectedly contains %q: %s", tc.notExpect, got)
			}
		})
	}
}

// TestApplyTemplateOneofEnumPathParam checks that the handlers set the oneof
// wrapper before they assign an enum path parameter through it.
func TestApplyTemplateOneofEnumPathParam(t *testing.T) {
	for _, syntax := range []string{"proto2", "proto3"} {
		t.Run(syntax, func(t *testing.T) {
			fileDesc := &descriptorpb.FileDescriptorProto{
				Name:    proto.String("example.proto"),
				Package: proto.String("example"),
				Syntax:  proto.String(syntax),
				Options: &descriptorpb.FileOptions{GoPackage: proto.String("example.com/example;example_pb")},
				EnumType: []*descriptorpb.EnumDescriptorProto{{
					Name:  proto.String("Color"),
					Value: []*descriptorpb.EnumValueDescriptorProto{{Name: proto.String("RED"), Number: proto.Int32(0)}},
				}},
				MessageType: []*descriptorpb.DescriptorProto{{
					Name: proto.String("ExampleMessage"),
					Field: []*descriptorpb.FieldDescriptorProto{{
						Name:       proto.String("kind"),
						Number:     proto.Int32(1),
						Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:       descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
						TypeName:   proto.String(".example.Color"),
						OneofIndex: proto.Int32(0),
					}},
					OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("choice")}},
				}},
			}
			reg := descriptor.NewRegistry()
			if err := reg.Load(&pluginpb.CodeGeneratorRequest{ProtoFile: []*descriptorpb.FileDescriptorProto{fileDesc}}); err != nil {
				t.Fatalf("registry load failed: %v", err)
			}
			msg, err := reg.LookupMsg("", ".example.ExampleMessage")
			if err != nil {
				t.Fatalf("reg.LookupMsg failed: %v", err)
			}
			meth := &descriptor.Method{
				MethodDescriptorProto: &descriptorpb.MethodDescriptorProto{Name: proto.String("Example")},
				RequestType:           msg,
				ResponseType:          msg,
			}
			svc := &descriptor.Service{
				File:                   msg.File,
				ServiceDescriptorProto: &descriptorpb.ServiceDescriptorProto{Name: proto.String("ExampleService")},
				Methods:                []*descriptor.Method{meth},
			}
			meth.Service = svc
			meth.Bindings = []*descriptor.Binding{{
				Method:     meth,
				HTTPMethod: "GET",
				PathTmpl:   compilePath(t, "/v1/{kind}"),
				PathParams: []descriptor.Parameter{{
					FieldPath: descriptor.FieldPath{{Name: "kind", Target: msg.Fields[0]}},
					Target:    msg.Fields[0],
					Method:    meth,
				}},
			}}
			msg.File.Services = []*descriptor.Service{svc}

			got, err := applyTemplate(param{File: msg.File, RegisterFuncSuffix: "Handler"}, reg)
			if err != nil {
				t.Fatalf("applyTemplate failed: %v", err)
			}
			if n := strings.Count(got, "protoReq.Choice =&ExampleMessage_Kind{}"); n != 2 {
				t.Errorf("generated code sets the oneof wrapper %d times (want 2, for client and local handlers): %s", n, got)
			}
		})
	}
}

func TestApplyTemplateOpaqueNonMessageBody(t *testing.T) {
	updateMaskDesc := &descriptorpb.FieldDescriptorProto{
		Name:     proto.String("update_mask"),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
		TypeName: proto.String(".google.protobuf.FieldMask"),
		Number:   proto.Int32(2),
	}
	stringField := &descriptorpb.FieldDescriptorProto{
		Name:   proto.String("data"),
		Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
		Number: proto.Int32(1),
	}
	repeatedField := proto.Clone(stringField).(*descriptorpb.FieldDescriptorProto)
	repeatedField.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	repeatedMsgField := proto.Clone(repeatedField).(*descriptorpb.FieldDescriptorProto)
	repeatedMsgField.Type = descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()
	repeatedMsgField.TypeName = proto.String(".example.ExampleMessage")
	msgField := proto.Clone(repeatedMsgField).(*descriptorpb.FieldDescriptorProto)
	msgField.Label = descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()

	tcs := map[string]struct {
		field     *descriptorpb.FieldDescriptorProto
		expect    []string
		notExpect []string
	}{
		"string": {
			field:     stringField,
			expect:    []string{"bodyData := protoReq.GetData()", "dec.Decode(&bodyData)", "protoReq.SetData(bodyData)"},
			notExpect: []string{"FieldMaskFromRequestBody"},
		},
		"repeated string": {
			field:     repeatedField,
			expect:    []string{"bodyData := protoReq.GetData()", "dec.Decode(&bodyData)", "protoReq.SetData(bodyData)"},
			notExpect: []string{"FieldMaskFromRequestBody"},
		},
		"repeated message": {
			field:     repeatedMsgField,
			expect:    []string{"bodyData := protoReq.GetData()", "dec.Decode(&bodyData)", "protoReq.SetData(bodyData)"},
			notExpect: []string{"bodyData := &ExampleMessage{}", "FieldMaskFromRequestBody"},
		},
		"message": {
			field:     msgField,
			expect:    []string{"bodyData := &ExampleMessage{}", "protoReq.SetData(bodyData)", "FieldMaskFromRequestBody(newReader(), protoReq.GetData())"},
			notExpect: []string{"bodyData := protoReq.GetData()"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			msgdesc := &descriptorpb.DescriptorProto{
				Name:  proto.String("ExampleMessage"),
				Field: []*descriptorpb.FieldDescriptorProto{proto.Clone(tc.field).(*descriptorpb.FieldDescriptorProto), updateMaskDesc},
			}
			meth := &descriptorpb.MethodDescriptorProto{
				Name:       proto.String("Example"),
				InputType:  proto.String("ExampleMessage"),
				OutputType: proto.String("ExampleMessage"),
			}
			svc := &descriptorpb.ServiceDescriptorProto{
				Name:   proto.String("ExampleService"),
				Method: []*descriptorpb.MethodDescriptorProto{meth},
			}
			fileDesc := &descriptorpb.FileDescriptorProto{
				Name:        proto.String("example.proto"),
				Package:     proto.String("example"),
				Syntax:      proto.String("proto3"),
				Dependency:  []string{"google/protobuf/field_mask.proto"},
				MessageType: []*descriptorpb.DescriptorProto{msgdesc},
				Service:     []*descriptorpb.ServiceDescriptorProto{svc},
				Options: &descriptorpb.FileOptions{
					GoPackage: proto.String("example.com/path/to/example/example.pb;example_pb"),
				},
			}
			msg := &descriptor.Message{DescriptorProto: msgdesc}
			bodyField := &descriptor.Field{Message: msg, FieldDescriptorProto: msgdesc.Field[0]}
			msg.Fields = []*descriptor.Field{bodyField, {Message: msg, FieldDescriptorProto: msgdesc.Field[1]}}
			file := descriptor.File{
				FileDescriptorProto: fileDesc,
				GoPkg: descriptor.GoPackage{
					Path: "example.com/path/to/example/example.pb",
					Name: "example_pb",
				},
				Messages: []*descriptor.Message{msg},
				Services: []*descriptor.Service{
					{
						ServiceDescriptorProto: svc,
						Methods: []*descriptor.Method{
							{
								MethodDescriptorProto: meth,
								RequestType:           msg,
								ResponseType:          msg,
								Bindings: []*descriptor.Binding{
									{
										HTTPMethod: "PATCH",
										Body: &descriptor.Body{FieldPath: descriptor.FieldPath{descriptor.FieldPathComponent{
											Name:   "data",
											Target: bodyField,
										}}},
									},
								},
							},
						},
					},
				},
			}

			reg := descriptor.NewRegistry()
			req := &pluginpb.CodeGeneratorRequest{
				FileToGenerate: []string{"example.proto"},
				ProtoFile:      []*descriptorpb.FileDescriptorProto{protodesc.ToFileDescriptorProto(fieldmaskpb.File_google_protobuf_field_mask_proto), fileDesc},
			}
			if err := reg.Load(req); err != nil {
				t.Fatalf("registry load failed: %v", err)
			}

			got, err := applyTemplate(param{
				File:               crossLinkFixture(&file),
				RegisterFuncSuffix: "Handler",
				AllowPatchFeature:  true,
				UseOpaqueAPI:       true,
			}, reg)
			if err != nil {
				t.Fatalf("applyTemplate failed: %v", err)
			}
			for _, want := range tc.expect {
				if !strings.Contains(got, want) {
					t.Errorf("generated code missing %q: %s", want, got)
				}
			}
			for _, notWant := range tc.notExpect {
				if strings.Contains(got, notWant) {
					t.Errorf("generated code unexpectedly contains %q: %s", notWant, got)
				}
			}
		})
	}
}

func TestApplyTemplateRequestWithClientStreaming(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:     proto.String("nested"),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String("NestedMessage"),
				Number:   proto.Int32(1),
			},
		},
	}
	nesteddesc := &descriptorpb.DescriptorProto{
		Name: proto.String("NestedMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:   proto.String("int32"),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
				Number: proto.Int32(1),
			},
			{
				Name:   proto.String("bool"),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				Number: proto.Int32(2),
			},
		},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:            proto.String("Echo"),
		InputType:       proto.String("ExampleMessage"),
		OutputType:      proto.String("ExampleMessage"),
		ClientStreaming: proto.Bool(true),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	for _, spec := range []struct {
		serverStreaming bool
		sigWant         string
	}{
		{
			serverStreaming: false,
			sigWant:         `func request_ExampleService_Echo_0(ctx context.Context, marshaler runtime.Marshaler, client ExampleServiceClient, req *http.Request, pathParams map[string]string) (proto.Message, runtime.ServerMetadata, error) {`,
		},
		{
			serverStreaming: true,
			sigWant:         `func request_ExampleService_Echo_0(ctx context.Context, cancel context.CancelCauseFunc, marshaler runtime.Marshaler, client ExampleServiceClient, req *http.Request, pathParams map[string]string) (ExampleService_EchoClient, runtime.ServerMetadata, error) {`,
		},
	} {
		meth.ServerStreaming = proto.Bool(spec.serverStreaming)

		msg := &descriptor.Message{
			DescriptorProto: msgdesc,
		}
		nested := &descriptor.Message{
			DescriptorProto: nesteddesc,
		}

		nestedField := &descriptor.Field{
			Message:              msg,
			FieldDescriptorProto: msg.GetField()[0],
		}
		intField := &descriptor.Field{
			Message:              nested,
			FieldDescriptorProto: nested.GetField()[0],
		}
		boolField := &descriptor.Field{
			Message:              nested,
			FieldDescriptorProto: nested.GetField()[1],
		}
		file := descriptor.File{
			FileDescriptorProto: &descriptorpb.FileDescriptorProto{
				Name:        proto.String("example.proto"),
				Package:     proto.String("example"),
				MessageType: []*descriptorpb.DescriptorProto{msgdesc, nesteddesc},
				Service:     []*descriptorpb.ServiceDescriptorProto{svc},
			},
			GoPkg: descriptor.GoPackage{
				Path: "example.com/path/to/example/example.pb",
				Name: "example_pb",
			},
			Messages: []*descriptor.Message{msg, nested},
			Services: []*descriptor.Service{
				{
					ServiceDescriptorProto: svc,
					Methods: []*descriptor.Method{
						{
							MethodDescriptorProto: meth,
							RequestType:           msg,
							ResponseType:          msg,
							Bindings: []*descriptor.Binding{
								{
									HTTPMethod: "POST",
									PathTmpl: httprule.Template{
										Version: 1,
										OpCodes: []int{0, 0},
									},
									PathParams: []descriptor.Parameter{
										{
											FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
												{
													Name:   "nested",
													Target: nestedField,
												},
												{
													Name:   "int32",
													Target: intField,
												},
											}),
											Target: intField,
										},
									},
									Body: &descriptor.Body{
										FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
											{
												Name:   "nested",
												Target: nestedField,
											},
											{
												Name:   "bool",
												Target: boolField,
											},
										}),
									},
								},
							},
						},
					},
				},
			},
		}
		got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
		if err != nil {
			t.Errorf("applyTemplate(%#v) failed with %v; want success", file, err)
			return
		}
		if want := spec.sigWant; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `func RegisterExampleServiceHandler(ctx context.Context, mux *runtime.ServeMux, conn *grpc.ClientConn) error {`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `pattern_ExampleService_Echo_0 = runtime.MustPattern(runtime.NewPattern(1, []int{0, 0}, []string(nil), ""))`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `grpclog.Errorf("Failed`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `mux.Handle(http.MethodPost,`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
	}
}

func TestApplyTemplateInProcess(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:     proto.String("nested"),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
				TypeName: proto.String("NestedMessage"),
				Number:   proto.Int32(1),
			},
		},
	}
	nesteddesc := &descriptorpb.DescriptorProto{
		Name: proto.String("NestedMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:   proto.String("int32"),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
				Number: proto.Int32(1),
			},
			{
				Name:   proto.String("bool"),
				Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:   descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum(),
				Number: proto.Int32(2),
			},
		},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:            proto.String("Echo"),
		InputType:       proto.String("ExampleMessage"),
		OutputType:      proto.String("ExampleMessage"),
		ClientStreaming: proto.Bool(true),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	for _, spec := range []struct {
		clientStreaming bool
		serverStreaming bool
		sigWant         []string
	}{
		{
			clientStreaming: false,
			serverStreaming: false,
			sigWant: []string{
				`func local_request_ExampleService_Echo_0(ctx context.Context, marshaler runtime.Marshaler, server ExampleServiceServer, req *http.Request, pathParams map[string]string) (proto.Message, runtime.ServerMetadata, error) {`,
				`resp, md, err := local_request_ExampleService_Echo_0(annotatedContext, inboundMarshaler, server, req, pathParams)`,
			},
		},
		{
			clientStreaming: true,
			serverStreaming: true,
			sigWant: []string{
				`err := status.Error(codes.Unimplemented, "streaming calls are not yet supported in the in-process transport")`,
			},
		},
		{
			clientStreaming: true,
			serverStreaming: false,
			sigWant: []string{
				`err := status.Error(codes.Unimplemented, "streaming calls are not yet supported in the in-process transport")`,
			},
		},
		{
			clientStreaming: false,
			serverStreaming: true,
			sigWant: []string{
				`err := status.Error(codes.Unimplemented, "streaming calls are not yet supported in the in-process transport")`,
			},
		},
	} {
		meth.ClientStreaming = proto.Bool(spec.clientStreaming)
		meth.ServerStreaming = proto.Bool(spec.serverStreaming)

		msg := &descriptor.Message{
			DescriptorProto: msgdesc,
		}
		nested := &descriptor.Message{
			DescriptorProto: nesteddesc,
		}

		nestedField := &descriptor.Field{
			Message:              msg,
			FieldDescriptorProto: msg.GetField()[0],
		}
		intField := &descriptor.Field{
			Message:              nested,
			FieldDescriptorProto: nested.GetField()[0],
		}
		boolField := &descriptor.Field{
			Message:              nested,
			FieldDescriptorProto: nested.GetField()[1],
		}
		file := descriptor.File{
			FileDescriptorProto: &descriptorpb.FileDescriptorProto{
				Name:        proto.String("example.proto"),
				Package:     proto.String("example"),
				MessageType: []*descriptorpb.DescriptorProto{msgdesc, nesteddesc},
				Service:     []*descriptorpb.ServiceDescriptorProto{svc},
			},
			GoPkg: descriptor.GoPackage{
				Path: "example.com/path/to/example/example.pb",
				Name: "example_pb",
			},
			Messages: []*descriptor.Message{msg, nested},
			Services: []*descriptor.Service{
				{
					ServiceDescriptorProto: svc,
					Methods: []*descriptor.Method{
						{
							MethodDescriptorProto: meth,
							RequestType:           msg,
							ResponseType:          msg,
							Bindings: []*descriptor.Binding{
								{
									HTTPMethod: "POST",
									PathTmpl: httprule.Template{
										Version: 1,
										OpCodes: []int{0, 0},
									},
									PathParams: []descriptor.Parameter{
										{
											FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
												{
													Name:   "nested",
													Target: nestedField,
												},
												{
													Name:   "int32",
													Target: intField,
												},
											}),
											Target: intField,
										},
									},
									Body: &descriptor.Body{
										FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
											{
												Name:   "nested",
												Target: nestedField,
											},
											{
												Name:   "bool",
												Target: boolField,
											},
										}),
									},
								},
							},
						},
					},
				},
			},
		}
		got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
		if err != nil {
			t.Errorf("applyTemplate(%#v) failed with %v; want success", file, err)
			return
		}

		for _, want := range spec.sigWant {
			if !strings.Contains(got, want) {
				t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
			}
		}

		if want := `func RegisterExampleServiceHandlerServer(ctx context.Context, mux *runtime.ServeMux, server ExampleServiceServer) error {`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `grpclog.Errorf("Failed`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `mux.Handle(http.MethodPost,`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
	}
}

func TestAllowPatchFeature(t *testing.T) {
	updateMaskDesc := &descriptorpb.FieldDescriptorProto{
		Name:     proto.String("UpdateMask"),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
		TypeName: proto.String(".google.protobuf.FieldMask"),
		Number:   proto.Int32(1),
	}
	msgdesc := &descriptorpb.DescriptorProto{
		Name:  proto.String("ExampleMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{updateMaskDesc},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Example"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	msg := &descriptor.Message{
		DescriptorProto: msgdesc,
	}
	updateMaskField := &descriptor.Field{
		Message:              msg,
		FieldDescriptorProto: updateMaskDesc,
	}
	msg.Fields = append(msg.Fields, updateMaskField)
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{msgdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "PATCH",
								Body: &descriptor.Body{FieldPath: descriptor.FieldPath{descriptor.FieldPathComponent{
									Name:   "abe",
									Target: msg.Fields[0],
								}}},
							},
						},
					},
				},
			},
		},
	}
	want := "if protoReq.UpdateMask == nil || len(protoReq.UpdateMask.GetPaths()) == 0 {\n"
	for _, allowPatchFeature := range []bool{true, false} {
		got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: allowPatchFeature}, descriptor.NewRegistry())
		if err != nil {
			t.Errorf("applyTemplate(%#v) failed with %v; want success", file, err)
			return
		}
		if allowPatchFeature {
			if want := `dec := marshaler.NewDecoder(newReader())`; !strings.Contains(got, want) {
				t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
			}
			if want := `dec.Decode(&protoReq.Abe)`; !strings.Contains(got, want) {
				t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
			}
			if !strings.Contains(got, want) {
				t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
			}
		} else {
			if strings.Contains(got, want) {
				t.Errorf("applyTemplate(%#v) = %s; want to _not_ contain %s", file, got, want)
			}
		}
		if want := `grpclog.Errorf("Failed`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
		if want := `mux.Handle(http.MethodPatch,`; !strings.Contains(got, want) {
			t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
		}
	}
}

func TestAllowPatchFeatureOneofBody(t *testing.T) {
	bodyDesc := &descriptorpb.FieldDescriptorProto{
		Name:       proto.String("abe"),
		Label:      descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:       descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
		TypeName:   proto.String(".example.BodyMessage"),
		Number:     proto.Int32(1),
		OneofIndex: proto.Int32(0),
	}
	updateMaskDesc := &descriptorpb.FieldDescriptorProto{
		Name:     proto.String("update_mask"),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
		TypeName: proto.String(".google.protobuf.FieldMask"),
		Number:   proto.Int32(2),
	}
	bodyMsgDesc := &descriptorpb.DescriptorProto{
		Name: proto.String("BodyMessage"),
	}
	msgdesc := &descriptorpb.DescriptorProto{
		Name:      proto.String("ExampleMessage"),
		Field:     []*descriptorpb.FieldDescriptorProto{bodyDesc, updateMaskDesc},
		OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("thing")}},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Example"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth},
	}
	bodyMsg := &descriptor.Message{DescriptorProto: bodyMsgDesc}
	msg := &descriptor.Message{DescriptorProto: msgdesc}
	bodyField := &descriptor.Field{Message: msg, FieldDescriptorProto: bodyDesc}
	msg.Fields = []*descriptor.Field{
		bodyField,
		{Message: msg, FieldDescriptorProto: updateMaskDesc},
	}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{msgdesc, bodyMsgDesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg, bodyMsg},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "PATCH",
								Body: &descriptor.Body{FieldPath: descriptor.FieldPath{descriptor.FieldPathComponent{
									Name:   "abe",
									Target: bodyField,
								}}},
							},
						},
					},
				},
			},
		},
	}
	got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Fatalf("applyTemplate(%#v) failed with %v; want success", file, err)
	}
	// The body field is a oneof member, so the request struct has no Abe
	// field; the field mask has to be read from the oneof wrapper the body
	// was decoded into, in both the remote and the local handler.
	want := "runtime.FieldMaskFromRequestBody(newReader(), protoReq.Thing.(*ExampleMessage_Abe).Abe)"
	if n := strings.Count(got, want); n != 2 {
		t.Errorf("applyTemplate(%#v) contains %q %d times; want 2:\n%s", file, want, n, got)
	}
	if notWant := "FieldMaskFromRequestBody(newReader(), protoReq.Abe)"; strings.Contains(got, notWant) {
		t.Errorf("applyTemplate(%#v) = %s; want to not contain %s", file, got, notWant)
	}
}

func TestIdentifierCapitalization(t *testing.T) {
	msgdesc1 := &descriptorpb.DescriptorProto{
		Name: proto.String("Exam_pleRequest"),
	}
	msgdesc2 := &descriptorpb.DescriptorProto{
		Name: proto.String("example_response"),
	}
	meth1 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("ExampleGe2t"),
		InputType:  proto.String("Exam_pleRequest"),
		OutputType: proto.String("example_response"),
	}
	meth2 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Exampl_ePost"),
		InputType:  proto.String("Exam_pleRequest"),
		OutputType: proto.String("example_response"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("Example"),
		Method: []*descriptorpb.MethodDescriptorProto{meth1, meth2},
	}
	msg1 := &descriptor.Message{
		DescriptorProto: msgdesc1,
	}
	msg2 := &descriptor.Message{
		DescriptorProto: msgdesc2,
	}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			Dependency:  []string{"a.example/b/c.proto", "a.example/d/e.proto"},
			MessageType: []*descriptorpb.DescriptorProto{msgdesc1, msgdesc2},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg1, msg2},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth1,
						RequestType:           msg1,
						ResponseType:          msg1,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "GET",
								Body:       &descriptor.Body{FieldPath: nil},
							},
						},
					},
				},
			},
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth2,
						RequestType:           msg2,
						ResponseType:          msg2,
						Bindings: []*descriptor.Binding{
							{
								HTTPMethod: "POST",
								Body:       &descriptor.Body{FieldPath: nil},
							},
						},
					},
				},
			},
		},
	}

	got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Errorf("applyTemplate(%#v) failed with %v; want success", file, err)
		return
	}
	if want := `msg, err := client.ExampleGe2T(ctx, &protoReq, grpc.Header(&metadata.HeaderMD)`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `msg, err := client.ExamplEPost(ctx, &protoReq, grpc.Header(&metadata.HeaderMD)`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `var (
		protoReq ExamPleRequest`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `var (
		protoReq ExampleResponse`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `grpclog.Errorf("Failed`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `mux.Handle(http.MethodGet,`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
	if want := `mux.Handle(http.MethodPost,`; !strings.Contains(got, want) {
		t.Errorf("applyTemplate(%#v) = %s; want to contain %s", file, got, want)
	}
}

func TestDuplicatePathsInSameService(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:     proto.String("nested"),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
				TypeName: proto.String(".google.protobuf.StringValue"),
				Number:   proto.Int32(1),
			},
		},
	}
	meth1 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Echo"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	meth2 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Echo2"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth1, meth2},
	}
	msg := &descriptor.Message{
		DescriptorProto: msgdesc,
	}
	binding := &descriptor.Binding{
		Index:      1,
		PathTmpl:   compilePath(t, "/v1/example/echo"),
		HTTPMethod: "GET",
		PathParams: nil,
		Body:       nil,
	}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{msgdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth1,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings:              []*descriptor.Binding{binding},
					},
					{
						MethodDescriptorProto: meth2,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings:              []*descriptor.Binding{binding},
					},
				},
			},
		},
	}
	_, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err == nil {
		t.Errorf("applyTemplate(%#v) succeeded; want an error", file)
		return
	}
}

func TestDuplicatePathsInDifferentService(t *testing.T) {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
		Field: []*descriptorpb.FieldDescriptorProto{
			{
				Name:     proto.String("nested"),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
				TypeName: proto.String(".google.protobuf.StringValue"),
				Number:   proto.Int32(1),
			},
		},
	}
	meth1 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Echo"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	meth2 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Echo2"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	svc1 := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleServiceNumberOne"),
		Method: []*descriptorpb.MethodDescriptorProto{meth1, meth2},
	}
	svc2 := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleServiceNumberTwo"),
		Method: []*descriptorpb.MethodDescriptorProto{meth1, meth2},
	}
	msg := &descriptor.Message{
		DescriptorProto: msgdesc,
	}
	binding := &descriptor.Binding{
		Index:      1,
		PathTmpl:   compilePath(t, "/v1/example/echo"),
		HTTPMethod: "GET",
		PathParams: nil,
		Body:       nil,
	}
	file := descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			MessageType: []*descriptorpb.DescriptorProto{msgdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc1, svc2},
		},
		GoPkg: descriptor.GoPackage{
			Path: "example.com/path/to/example/example.pb",
			Name: "example_pb",
		},
		Messages: []*descriptor.Message{msg},
		Services: []*descriptor.Service{
			{
				ServiceDescriptorProto: svc1,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth1,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings:              []*descriptor.Binding{binding},
					},
				},
			},
			{
				ServiceDescriptorProto: svc2,
				Methods: []*descriptor.Method{
					{
						MethodDescriptorProto: meth2,
						RequestType:           msg,
						ResponseType:          msg,
						Bindings:              []*descriptor.Binding{binding},
					},
				},
			},
		},
	}
	_, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", AllowPatchFeature: true}, descriptor.NewRegistry())
	if err != nil {
		t.Errorf("applyTemplate(%#v) failed; want success - %s", file, err)
		return
	}
}

func TestApplyTemplateNestedRepeatedPathParam(t *testing.T) {
	for _, tc := range []struct {
		name      string
		separator string
		sep       string
		opaque    bool
		clear     string
	}{
		{name: "csv", separator: "csv", sep: `","`, clear: "parent.Ids = nil"},
		{name: "pipes", separator: "pipes", sep: `"|"`, clear: "parent.Ids = nil"},
		{name: "opaque", separator: "csv", sep: `","`, opaque: true, clear: "parent.SetIds(nil)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			innerdesc := &descriptorpb.DescriptorProto{
				Name: proto.String("Inner"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("ids"),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(),
						Number: proto.Int32(1),
					},
				},
			}
			outerdesc := &descriptorpb.DescriptorProto{
				Name: proto.String("Outer"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("inner"),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".example.Inner"),
						Number:   proto.Int32(1),
					},
				},
			}
			meth := &descriptorpb.MethodDescriptorProto{
				Name:       proto.String("Get"),
				InputType:  proto.String(".example.Outer"),
				OutputType: proto.String(".example.Outer"),
			}
			svc := &descriptorpb.ServiceDescriptorProto{
				Name:   proto.String("ExampleService"),
				Method: []*descriptorpb.MethodDescriptorProto{meth},
			}
			fileDesc := &descriptorpb.FileDescriptorProto{
				Name:        proto.String("example.proto"),
				Package:     proto.String("example"),
				Syntax:      proto.String("proto3"),
				MessageType: []*descriptorpb.DescriptorProto{innerdesc, outerdesc},
				Service:     []*descriptorpb.ServiceDescriptorProto{svc},
				Options: &descriptorpb.FileOptions{
					GoPackage: proto.String("example.com/path/to/example/example.pb;example_pb"),
				},
			}

			inner := &descriptor.Message{DescriptorProto: innerdesc}
			idsField := &descriptor.Field{Message: inner, FieldDescriptorProto: innerdesc.Field[0]}
			inner.Fields = []*descriptor.Field{idsField}
			outer := &descriptor.Message{DescriptorProto: outerdesc}
			innerField := &descriptor.Field{Message: outer, FieldDescriptorProto: outerdesc.Field[0]}
			outer.Fields = []*descriptor.Field{innerField}

			file := descriptor.File{
				FileDescriptorProto: fileDesc,
				GoPkg: descriptor.GoPackage{
					Path: "example.com/path/to/example/example.pb",
					Name: "example_pb",
				},
				Messages: []*descriptor.Message{inner, outer},
				Services: []*descriptor.Service{
					{
						ServiceDescriptorProto: svc,
						Methods: []*descriptor.Method{
							{
								MethodDescriptorProto: meth,
								RequestType:           outer,
								ResponseType:          outer,
								Bindings: []*descriptor.Binding{
									{
										HTTPMethod: "GET",
										PathTmpl:   compilePath(t, "/v1/{inner.ids}"),
										PathParams: []descriptor.Parameter{
											{
												FieldPath: descriptor.FieldPath([]descriptor.FieldPathComponent{
													{Name: "inner", Target: innerField},
													{Name: "ids", Target: idsField},
												}),
												Target: idsField,
											},
										},
									},
								},
							},
						},
					},
				},
			}

			reg := descriptor.NewRegistry()
			if err := reg.SetRepeatedPathParamSeparator(tc.separator); err != nil {
				t.Fatalf("reg.SetRepeatedPathParamSeparator(%q) failed with %v; want success", tc.separator, err)
			}
			got, err := applyTemplate(param{File: crossLinkFixture(&file), RegisterFuncSuffix: "Handler", UseOpaqueAPI: tc.opaque}, reg)
			if err != nil {
				t.Fatalf("applyTemplate(...) failed with %v; want success", err)
			}
			if _, err := format.Source([]byte(got)); err != nil {
				t.Fatalf("format.Source(applyTemplate(...)) failed with %v; want success\n%s", err, got)
			}

			// The value of a repeated path parameter is a list joined by the
			// separator, and must be split the same way as for a top-level one.
			// runtime.StringSlice returns an error on invalid UTF-8, so it must
			// be checked before clearing the field or iterating over vals, using
			// the outer err so a binding with only this path param compiles.
			want := "var vals []string\n\t\tvals, err = runtime.StringSlice(val, " + tc.sep + ")\n\t\tif err != nil {\n\t\t\treturn nil, metadata, status.Errorf(codes.InvalidArgument, \"type mismatch, parameter: %s, error: %v\", \"inner.ids\", err)\n\t\t}"
			if n := strings.Count(got, want); n != 2 {
				t.Errorf("applyTemplate(...) contains %q %d times; want 2 (remote and local handler)\n%s", want, n, got)
			}
			if strings.Contains(got, `runtime.PopulateFieldFromPath(&protoReq, "inner.ids", val)`) {
				t.Errorf("applyTemplate(...) populates %q with the whole unsplit value\n%s", "inner.ids", got)
			}
			// The values must replace those from the request body, not be added to them.
			want = "if parent := protoReq.GetInner(); parent != nil {\n\t\t\t" + tc.clear
			if n := strings.Count(got, want); n != 2 {
				t.Errorf("applyTemplate(...) contains %q %d times; want 2 (remote and local handler)\n%s", want, n, got)
			}
		})
	}
}

func TestFieldMaskFieldNameClash(t *testing.T) {
	// protoc-gen-go calls the struct field Reset_ because messages have a Reset method.
	b := binding{Binding: &descriptor.Binding{Method: &descriptor.Method{
		RequestType: &descriptor.Message{Fields: []*descriptor.Field{{
			FieldDescriptorProto: &descriptorpb.FieldDescriptorProto{
				Name:     proto.String("reset"),
				TypeName: proto.String(".google.protobuf.FieldMask"),
			},
			GoName: "Reset_",
		}}},
	}}}
	if got, want := b.FieldMaskField(), "Reset_"; got != want {
		t.Errorf("FieldMaskField() = %q; want %q", got, want)
	}
	b.UseOpaqueAPI = true
	if got, want := b.FieldMaskField(), "Reset"; got != want {
		t.Errorf("FieldMaskField() with the opaque API = %q; want %q", got, want)
	}
}
