package gengateway

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

func newExampleFileDescriptorWithGoPkg(gp *descriptor.GoPackage, filenamePrefix string) *descriptor.File {
	msgdesc := &descriptorpb.DescriptorProto{
		Name: proto.String("ExampleMessage"),
	}
	msg := &descriptor.Message{
		DescriptorProto: msgdesc,
	}
	msg1 := &descriptor.Message{
		DescriptorProto: msgdesc,
		File: &descriptor.File{
			GoPkg: descriptor.GoPackage{
				Path: "github.com/golang/protobuf/ptypes/empty",
				Name: "emptypb",
			},
		},
	}
	meth := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("Example"),
		InputType:  proto.String("ExampleMessage"),
		OutputType: proto.String("ExampleMessage"),
	}
	meth1 := &descriptorpb.MethodDescriptorProto{
		Name:       proto.String("ExampleWithoutBindings"),
		InputType:  proto.String("empty.Empty"),
		OutputType: proto.String("empty.Empty"),
	}
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String("ExampleService"),
		Method: []*descriptorpb.MethodDescriptorProto{meth, meth1},
	}
	return &descriptor.File{
		FileDescriptorProto: &descriptorpb.FileDescriptorProto{
			Name:        proto.String("example.proto"),
			Package:     proto.String("example"),
			Dependency:  []string{"a.example/b/c.proto", "a.example/d/e.proto"},
			MessageType: []*descriptorpb.DescriptorProto{msgdesc},
			Service:     []*descriptorpb.ServiceDescriptorProto{svc},
		},
		GoPkg:                   *gp,
		GeneratedFilenamePrefix: filenamePrefix,
		Messages:                []*descriptor.Message{msg},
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
					{
						MethodDescriptorProto: meth1,
						RequestType:           msg1,
						ResponseType:          msg1,
					},
				},
			},
		},
	}
}

func TestGenerator_Generate(t *testing.T) {

	// Test with Open Struct API (default)
	t.Run("OpenStructAPI", func(t *testing.T) {
		testGeneratorGenerate(t, false)
	})

	// Test with Opaque API
	t.Run("OpaqueAPI", func(t *testing.T) {
		testGeneratorGenerate(t, true)
	})
}

func testGeneratorGenerate(t *testing.T, useOpaqueAPI bool) {
	g := new(generator)
	g.reg = descriptor.NewRegistry()
	g.useOpaqueAPI = useOpaqueAPI
	result, err := g.Generate([]*descriptor.File{
		crossLinkFixture(newExampleFileDescriptorWithGoPkg(&descriptor.GoPackage{
			Path: "example.com/path/to/example",
			Name: "example_pb",
		}, "path/to/example")),
	})
	if err != nil {
		t.Fatalf("failed to generate stubs: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected to generate one file, got: %d", len(result))
	}
	expectedName := "path/to/example.pb.gw.go"
	gotName := result[0].GetName()
	if gotName != expectedName {
		t.Fatalf("invalid name %q, expected %q", gotName, expectedName)
	}
}

func TestAddBodyFieldImportsOpaqueOnly(t *testing.T) {
	reg, file := buildBodyImportTestFile(t)
	svc := file.Services[0]
	m := svc.Methods[0]

	bookField := m.RequestType.Fields[0]
	bookMessage, err := reg.LookupMsg("", ".example.sub.CreateBook")
	if err != nil {
		t.Fatalf("lookup book message: %v", err)
	}
	bookField.FieldMessage = bookMessage

	bodyPath := descriptor.FieldPath{
		{
			Name:   bookField.GetName(),
			Target: bookField,
		},
	}
	m.Bindings = []*descriptor.Binding{
		{
			HTTPMethod: "POST",
			Body: &descriptor.Body{
				FieldPath: bodyPath,
			},
		},
	}

	g := &generator{
		reg:          reg,
		useOpaqueAPI: false,
	}

	if got := g.addBodyFieldImports(file, m, map[string]bool{}); len(got) != 0 {
		t.Fatalf("expected no imports when opaque API disabled, got %v", got)
	}

	g.useOpaqueAPI = true
	imports := g.addBodyFieldImports(file, m, map[string]bool{})
	if len(imports) != 1 {
		t.Fatalf("expected 1 import when opaque API enabled, got %d", len(imports))
	}
	if imports[0].Path != bookMessage.File.GoPkg.Path {
		t.Fatalf("import path mismatch: got %q want %q", imports[0].Path, bookMessage.File.GoPkg.Path)
	}
}

func TestGenerateResponseBodyImportsResponseTypePackage(t *testing.T) {
	const responsePkg = "example.com/sub"

	for _, tc := range []struct {
		name         string
		responseBody bool
		wantImport   bool
	}{
		{name: "ResponseBodySet", responseBody: true, wantImport: true},
		{name: "ResponseBodyUnset", responseBody: false, wantImport: false},
	} {
		for _, useOpaqueAPI := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/UseOpaqueAPI=%t", tc.name, useOpaqueAPI), func(t *testing.T) {
				reg, file := buildResponseBodyImportTestFile(t)
				m := file.Services[0].Methods[0]
				binding := &descriptor.Binding{HTTPMethod: "GET"}
				if tc.responseBody {
					nameField := m.ResponseType.Fields[0]
					binding.ResponseBody = &descriptor.Body{
						FieldPath: descriptor.FieldPath{
							{Name: nameField.GetName(), Target: nameField},
						},
					}
				}
				m.Bindings = []*descriptor.Binding{binding}
				crossLinkFixture(file)

				g := New(reg, false, "Handler", false, false, useOpaqueAPI)
				result, err := g.Generate([]*descriptor.File{file})
				if err != nil {
					t.Fatalf("failed to generate stubs: %v", err)
				}
				if len(result) != 1 {
					t.Fatalf("expected to generate one file, got: %d", len(result))
				}

				got := strings.Contains(result[0].GetContent(), strconv.Quote(responsePkg))
				if got != tc.wantImport {
					t.Errorf("import of %q present = %t, want %t\n%s", responsePkg, got, tc.wantImport, result[0].GetContent())
				}
			})
		}
	}
}

func TestGenerateEditionsPathParamPresence(t *testing.T) {
	// Without features.field_presence = IMPLICIT, an editions scalar field has
	// explicit presence and protoc-gen-go declares it as a pointer.
	for _, tc := range []struct {
		name     string
		presence descriptorpb.FeatureSet_FieldPresence
		want     []string
	}{
		{
			name:     "explicit",
			presence: descriptorpb.FeatureSet_EXPLICIT,
			want: []string{
				"protoReq.Name, err = runtime.StringP(val)",
				"protoReq.Id, err = runtime.Int64P(val)",
				"protoReq.Color = Color(e).Enum()",
			},
		},
		{
			name:     "implicit",
			presence: descriptorpb.FeatureSet_IMPLICIT,
			want: []string{
				"protoReq.Name, err = runtime.String(val)",
				"protoReq.Id, err = runtime.Int64(val)",
				"protoReq.Color = Color(e)\n",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := func(name string, number int32, typ descriptorpb.FieldDescriptorProto_Type) *descriptorpb.FieldDescriptorProto {
				return &descriptorpb.FieldDescriptorProto{
					Name:   proto.String(name),
					Number: proto.Int32(number),
					Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
					Type:   typ.Enum(),
				}
			}
			color := field("color", 3, descriptorpb.FieldDescriptorProto_TYPE_ENUM)
			color.TypeName = proto.String(".example.Color")

			methodOptions := &descriptorpb.MethodOptions{}
			proto.SetExtension(methodOptions, annotations.E_Http, &annotations.HttpRule{
				Pattern: &annotations.HttpRule_Get{Get: "/v1/{name}/{id}/{color}"},
			})

			req := &pluginpb.CodeGeneratorRequest{
				FileToGenerate: []string{"svc.proto"},
				ProtoFile: []*descriptorpb.FileDescriptorProto{{
					Name:    proto.String("svc.proto"),
					Package: proto.String("example"),
					Syntax:  proto.String("editions"),
					Edition: descriptorpb.Edition_EDITION_2023.Enum(),
					Options: &descriptorpb.FileOptions{
						GoPackage: proto.String("example.com/svc;svcpb"),
						Features:  &descriptorpb.FeatureSet{FieldPresence: tc.presence.Enum()},
					},
					EnumType: []*descriptorpb.EnumDescriptorProto{{
						Name: proto.String("Color"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("COLOR_UNSPECIFIED"), Number: proto.Int32(0)},
						},
					}},
					MessageType: []*descriptorpb.DescriptorProto{{
						Name: proto.String("GetBookRequest"),
						Field: []*descriptorpb.FieldDescriptorProto{
							field("name", 1, descriptorpb.FieldDescriptorProto_TYPE_STRING),
							field("id", 2, descriptorpb.FieldDescriptorProto_TYPE_INT64),
							color,
						},
					}},
					Service: []*descriptorpb.ServiceDescriptorProto{{
						Name: proto.String("LibraryService"),
						Method: []*descriptorpb.MethodDescriptorProto{{
							Name:       proto.String("GetBook"),
							InputType:  proto.String(".example.GetBookRequest"),
							OutputType: proto.String(".example.GetBookRequest"),
							Options:    methodOptions,
						}},
					}},
				}},
			}

			reg := descriptor.NewRegistry()
			if err := reg.Load(req); err != nil {
				t.Fatalf("registry load failed: %v", err)
			}
			file, err := reg.LookupFile("svc.proto")
			if err != nil {
				t.Fatalf("lookup svc file: %v", err)
			}

			g := New(reg, false, "Handler", false, false, false)
			result, err := g.Generate([]*descriptor.File{crossLinkFixture(file)})
			if err != nil {
				t.Fatalf("failed to generate stubs: %v", err)
			}
			if len(result) != 1 {
				t.Fatalf("expected to generate one file, got: %d", len(result))
			}

			for _, want := range tc.want {
				if !strings.Contains(result[0].GetContent(), want) {
					t.Errorf("generated code does not contain %q\n%s", want, result[0].GetContent())
				}
			}
		})
	}
}

func buildResponseBodyImportTestFile(t *testing.T) (*descriptor.Registry, *descriptor.File) {
	t.Helper()

	subFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("sub.proto"),
		Package: proto.String("example.sub"),
		Syntax:  proto.String("proto3"),
		Options: &descriptorpb.FileOptions{
			GoPackage: proto.String("example.com/sub;subpb"),
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Book"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:   proto.String("name"),
						Number: proto.Int32(1),
						Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
					},
				},
			},
		},
	}

	mainFile := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("svc.proto"),
		Package:    proto.String("example.svc"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"sub.proto"},
		Options: &descriptorpb.FileOptions{
			GoPackage: proto.String("example.com/svc;svcpb"),
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("GetBookRequest"),
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("LibraryService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("GetBook"),
						InputType:  proto.String(".example.svc.GetBookRequest"),
						OutputType: proto.String(".example.sub.Book"),
					},
				},
			},
		},
	}

	req := &pluginpb.CodeGeneratorRequest{
		ProtoFile:      []*descriptorpb.FileDescriptorProto{subFile, mainFile},
		FileToGenerate: []string{"svc.proto"},
		CompilerVersion: &pluginpb.Version{
			Major: proto.Int32(3),
			Minor: proto.Int32(21),
		},
	}

	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load failed: %v", err)
	}

	file, err := reg.LookupFile("svc.proto")
	if err != nil {
		t.Fatalf("lookup svc file: %v", err)
	}
	return reg, crossLinkFixture(file)
}

func buildBodyImportTestFile(t *testing.T) (*descriptor.Registry, *descriptor.File) {
	t.Helper()

	subFile := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("sub.proto"),
		Package: proto.String("example.sub"),
		Syntax:  proto.String("proto3"),
		Options: &descriptorpb.FileOptions{
			GoPackage: proto.String("example.com/sub;subpb"),
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("CreateBook"),
			},
		},
	}

	mainFile := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("svc.proto"),
		Package:    proto.String("example.svc"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"sub.proto"},
		Options: &descriptorpb.FileOptions{
			GoPackage: proto.String("example.com/svc;svcpb"),
		},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("CreateBookRequest"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto.String("book"),
						Number:   proto.Int32(1),
						Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
						Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
						TypeName: proto.String(".example.sub.CreateBook"),
					},
				},
			},
			{
				Name: proto.String("CreateBookResponse"),
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto.String("LibraryService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto.String("CreateBook"),
						InputType:  proto.String(".example.svc.CreateBookRequest"),
						OutputType: proto.String(".example.svc.CreateBookResponse"),
					},
				},
			},
		},
	}

	req := &pluginpb.CodeGeneratorRequest{
		ProtoFile:      []*descriptorpb.FileDescriptorProto{subFile, mainFile},
		FileToGenerate: []string{"svc.proto"},
		CompilerVersion: &pluginpb.Version{
			Major: proto.Int32(3),
			Minor: proto.Int32(21),
		},
	}

	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load failed: %v", err)
	}

	file, err := reg.LookupFile("svc.proto")
	if err != nil {
		t.Fatalf("lookup svc file: %v", err)
	}
	return reg, crossLinkFixture(file)
}
