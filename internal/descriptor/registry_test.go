package descriptor

import (
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor/openapiconfig"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

func newGeneratorFromSources(req *pluginpb.CodeGeneratorRequest, sources ...string) (*protogen.Plugin, error) {
	for _, src := range sources {
		var fd descriptorpb.FileDescriptorProto
		if err := prototext.Unmarshal([]byte(src), &fd); err != nil {
			return nil, err
		}
		req.FileToGenerate = append(req.FileToGenerate, fd.GetName())
		req.ProtoFile = append(req.ProtoFile, &fd)
	}
	return protogen.Options{}.New(req)
}

func loadFileWithCodeGeneratorRequest(t *testing.T, reg *Registry, req *pluginpb.CodeGeneratorRequest, sources ...string) []*descriptorpb.FileDescriptorProto {
	t.Helper()
	plugin, err := newGeneratorFromSources(req, sources...)
	if err != nil {
		t.Fatalf("failed to create a generator: %v", err)
	}
	err = reg.LoadFromPlugin(plugin)
	if err != nil {
		t.Fatalf("failed to Registry.LoadFromPlugin(): %v", err)
	}
	return plugin.Request.ProtoFile
}

func loadFile(t *testing.T, reg *Registry, src string) *descriptorpb.FileDescriptorProto {
	t.Helper()
	fds := loadFileWithCodeGeneratorRequest(t, reg, &pluginpb.CodeGeneratorRequest{}, src)
	return fds[0]
}

func TestLoadFile(t *testing.T) {
	reg := NewRegistry()
	fd := loadFile(t, reg, `
		name: 'example.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
		message_type <
			name: 'ExampleMessage'
			field <
				name: 'str'
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				number: 1
			>
		>
	`)

	file := reg.files["example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example", Name: "example"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}

	msg, err := reg.LookupMsg("", ".example.ExampleMessage")
	if err != nil {
		t.Errorf("reg.LookupMsg(%q, %q)) failed with %v; want success", "", ".example.ExampleMessage", err)
		return
	}
	if got, want := msg.DescriptorProto, fd.MessageType[0]; got != want {
		t.Errorf("reg.lookupMsg(%q, %q).DescriptorProto = %#v; want %#v", "", ".example.ExampleMessage", got, want)
	}
	if got, want := msg.File, file; got != want {
		t.Errorf("msg.File = %v; want %v", got, want)
	}
	if got := msg.Outers; got != nil {
		t.Errorf("msg.Outers = %v; want %v", got, nil)
	}
	if got, want := len(msg.Fields), 1; got != want {
		t.Errorf("len(msg.Fields) = %d; want %d", got, want)
	} else if got, want := msg.Fields[0].FieldDescriptorProto, fd.MessageType[0].Field[0]; got != want {
		t.Errorf("msg.Fields[0].FieldDescriptorProto = %v; want %v", got, want)
	} else if got, want := msg.Fields[0].Message, msg; got != want {
		t.Errorf("msg.Fields[0].Message = %v; want %v", got, want)
	}

	if got, want := len(file.Messages), 1; got != want {
		t.Errorf("file.Meeesages = %#v; want %#v", file.Messages, []*Message{msg})
	}
	if got, want := file.Messages[0], msg; got != want {
		t.Errorf("file.Meeesages[0] = %v; want %v", got, want)
	}
}

func TestLoadFileNestedPackage(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, `
		name: 'example.proto'
		package: 'example.nested.nested2'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example.nested.nested2' >
	`)

	file := reg.files["example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example.nested.nested2", Name: "example_nested_nested2"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestLoadFileWithDir(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, `
		name: 'path/to/example.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	`)

	file := reg.files["path/to/example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example", Name: "example"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestLoadFileWithoutPackage(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, `
		name: 'path/to/example_file.proto'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example_file' >
	`)

	file := reg.files["path/to/example_file.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example_file", Name: "example_file"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestLoadFileWithMapping(t *testing.T) {
	reg := NewRegistry()
	loadFileWithCodeGeneratorRequest(t, reg, &pluginpb.CodeGeneratorRequest{
		Parameter: proto.String("Mpath/to/example.proto=example.com/proj/example/proto"),
	}, `
		name: 'path/to/example.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	`)

	file := reg.files["path/to/example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "example.com/proj/example/proto", Name: "example"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestLoadFileWithPackageNameCollision(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, `
		name: 'path/to/another.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	`)
	loadFile(t, reg, `
		name: 'path/to/example.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	`)
	if err := reg.ReserveGoPackageAlias("ioutil", "io/ioutil"); err != nil {
		t.Fatalf("reg.ReserveGoPackageAlias(%q) failed with %v; want success", "ioutil", err)
	}
	loadFile(t, reg, `
		name: 'path/to/ioutil.proto'
		package: 'ioutil'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/ioutil' >
	`)

	file := reg.files["path/to/another.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "path/to/another.proto")
		return
	}
	wantPkg := GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example", Name: "example"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}

	file = reg.files["path/to/example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "path/to/example.proto")
		return
	}
	wantPkg = GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example", Name: "example", Alias: ""}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}

	file = reg.files["path/to/ioutil.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "path/to/ioutil.proto")
		return
	}
	wantPkg = GoPackage{Path: "github.com/grpc-ecosystem/grpc-gateway/runtime/internal/ioutil", Name: "ioutil", Alias: "ioutil_0"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestLoadFileWithIdenticalGoPkg(t *testing.T) {
	reg := NewRegistry()
	loadFileWithCodeGeneratorRequest(t, reg, &pluginpb.CodeGeneratorRequest{
		Parameter: proto.String("Mpath/to/another.proto=example.com/example,Mpath/to/example.proto=example.com/example"),
	}, `
		name: 'path/to/another.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	`, `
		name: 'path/to/example.proto'
		package: 'example'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
	`)

	file := reg.files["path/to/example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "example.com/example", Name: "example"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}

	file = reg.files["path/to/another.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg = GoPackage{Path: "example.com/example", Name: "example"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

// TestLookupMsgWithoutPackage tests a case when there is no "package" directive.
// In Go, it is required to have a generated package so we rely on
// google.golang.org/protobuf/compiler/protogen to provide it.
func TestLookupMsgWithoutPackage(t *testing.T) {
	reg := NewRegistry()
	fd := loadFile(t, reg, `
		name: 'example.proto'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
		message_type <
			name: 'ExampleMessage'
			field <
				name: 'str'
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				number: 1
			>
		>
	`)

	msg, err := reg.LookupMsg("", ".ExampleMessage")
	if err != nil {
		t.Errorf("reg.LookupMsg(%q, %q)) failed with %v; want success", "", ".ExampleMessage", err)
		return
	}
	if got, want := msg.DescriptorProto, fd.MessageType[0]; got != want {
		t.Errorf("reg.lookupMsg(%q, %q).DescriptorProto = %#v; want %#v", "", ".ExampleMessage", got, want)
	}
}

func TestLookupMsgWithNestedPackage(t *testing.T) {
	reg := NewRegistry()
	fd := loadFile(t, reg, `
		name: 'example.proto'
		package: 'nested.nested2.mypackage'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
		message_type <
			name: 'ExampleMessage'
			field <
				name: 'str'
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				number: 1
			>
		>
	`)

	for _, name := range []string{
		"nested.nested2.mypackage.ExampleMessage",
		"nested2.mypackage.ExampleMessage",
		"mypackage.ExampleMessage",
		"ExampleMessage",
	} {
		msg, err := reg.LookupMsg("nested.nested2.mypackage", name)
		if err != nil {
			t.Errorf("reg.LookupMsg(%q, %q)) failed with %v; want success", ".nested.nested2.mypackage", name, err)
			return
		}
		if got, want := msg.DescriptorProto, fd.MessageType[0]; got != want {
			t.Errorf("reg.lookupMsg(%q, %q).DescriptorProto = %#v; want %#v", ".nested.nested2.mypackage", name, got, want)
		}
	}

	for _, loc := range []string{
		".nested.nested2.mypackage",
		"nested.nested2.mypackage",
		".nested.nested2",
		"nested.nested2",
		".nested",
		"nested",
		".",
		"",
		"somewhere.else",
	} {
		name := "nested.nested2.mypackage.ExampleMessage"
		msg, err := reg.LookupMsg(loc, name)
		if err != nil {
			t.Errorf("reg.LookupMsg(%q, %q)) failed with %v; want success", loc, name, err)
			return
		}
		if got, want := msg.DescriptorProto, fd.MessageType[0]; got != want {
			t.Errorf("reg.lookupMsg(%q, %q).DescriptorProto = %#v; want %#v", loc, name, got, want)
		}
	}

	for _, loc := range []string{
		".nested.nested2.mypackage",
		"nested.nested2.mypackage",
		".nested.nested2",
		"nested.nested2",
		".nested",
		"nested",
	} {
		name := "nested2.mypackage.ExampleMessage"
		msg, err := reg.LookupMsg(loc, name)
		if err != nil {
			t.Errorf("reg.LookupMsg(%q, %q)) failed with %v; want success", loc, name, err)
			return
		}
		if got, want := msg.DescriptorProto, fd.MessageType[0]; got != want {
			t.Errorf("reg.lookupMsg(%q, %q).DescriptorProto = %#v; want %#v", loc, name, got, want)
		}
	}
}

func TestLoadWithInconsistentTargetPackage(t *testing.T) {
	for _, spec := range []struct {
		req        string
		consistent bool
	}{
		// root package, explicit go package
		{
			req: `
				file_to_generate: 'a.proto'
				file_to_generate: 'b.proto'
				proto_file <
					name: 'a.proto'
					options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example.foo' >
					message_type < name: 'A' >
					service <
						name: "AService"
						method <
							name: "Meth"
							input_type: "A"
							output_type: "A"
							options <
								[google.api.http] < post: "/v1/a" body: "*" >
							>
						>
					>
				>
				proto_file <
					name: 'b.proto'
					options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example.foo' >
					message_type < name: 'B' >
					service <
						name: "BService"
						method <
							name: "Meth"
							input_type: "B"
							output_type: "B"
							options <
								[google.api.http] < post: "/v1/b" body: "*" >
							>
						>
					>
				>
			`,
			consistent: true,
		},
		// named package, explicit go package
		{
			req: `
				file_to_generate: 'a.proto'
				file_to_generate: 'b.proto'
				proto_file <
					name: 'a.proto'
					package: 'example.foo'
					options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example.foo' >
					message_type < name: 'A' >
					service <
						name: "AService"
						method <
							name: "Meth"
							input_type: "A"
							output_type: "A"
							options <
								[google.api.http] < post: "/v1/a" body: "*" >
							>
						>
					>
				>
				proto_file <
					name: 'b.proto'
					package: 'example.foo'
					options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example.foo' >
					message_type < name: 'B' >
					service <
						name: "BService"
						method <
							name: "Meth"
							input_type: "B"
							output_type: "B"
							options <
								[google.api.http] < post: "/v1/b" body: "*" >
							>
						>
					>
				>
			`,
			consistent: true,
		},
	} {
		var req pluginpb.CodeGeneratorRequest
		if err := prototext.Unmarshal([]byte(spec.req), &req); err != nil {
			t.Fatalf("proto.UnmarshalText(%s, &file) failed with %v; want success", spec.req, err)
		}
		_, err := newGeneratorFromSources(&req)
		if got, want := err == nil, spec.consistent; got != want {
			if want {
				t.Errorf("reg.Load(%s) failed with %v; want success", spec.req, err)
				continue
			}
			t.Errorf("reg.Load(%s) succeeded; want an package inconsistency error", spec.req)
		}
	}
}

func TestLoadIgnoreGoPackageOption(t *testing.T) {
	const src = `
		file_to_generate: 'a.proto'
		proto_file <
			name: 'a.proto'
			package: 'your.service.v1'
			message_type < name: 'StringMessage' >
			service <
				name: "YourService"
				method <
					name: "Echo"
					input_type: "StringMessage"
					output_type: "StringMessage"
				>
			>
		>
	`

	var reqWithoutOption pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(src), &reqWithoutOption); err != nil {
		t.Fatalf("prototext.Unmarshal(%s) failed with %v; want success", src, err)
	}
	reg := NewRegistry()
	if err := reg.Load(&reqWithoutOption); err == nil {
		t.Fatalf("reg.Load() succeeded for a proto file with no go_package option and SetIgnoreGoPackageOption not set; want an error (this pins today's documented, intentional behavior for protoc-gen-grpc-gateway; see issue #2127)")
	}

	var reqWithOption pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(src), &reqWithOption); err != nil {
		t.Fatalf("prototext.Unmarshal(%s) failed with %v; want success", src, err)
	}
	regWithOption := NewRegistry()
	regWithOption.SetIgnoreGoPackageOption(true)
	if err := regWithOption.Load(&reqWithOption); err != nil {
		t.Fatalf("reg.Load() failed with %v after SetIgnoreGoPackageOption(true) for a proto file with no go_package option; want success", err)
	}
}

func TestLoadIgnoreGoPackageOptionRespectsMFlag(t *testing.T) {
	const src = `
		file_to_generate: 'a.proto'
		parameter: 'Ma.proto=explicit/override/path'
		proto_file <
			name: 'a.proto'
			package: 'your.service.v1'
			message_type < name: 'StringMessage' >
			service <
				name: "YourService"
				method <
					name: "Echo"
					input_type: "StringMessage"
					output_type: "StringMessage"
				>
			>
		>
	`
	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(src), &req); err != nil {
		t.Fatalf("prototext.Unmarshal(%s) failed with %v; want success", src, err)
	}
	reg := NewRegistry()
	reg.SetIgnoreGoPackageOption(true)
	if err := reg.Load(&req); err != nil {
		t.Fatalf("reg.Load() failed with %v after SetIgnoreGoPackageOption(true) with an explicit M-flag present; want success", err)
	}
	f, err := reg.LookupFile("a.proto")
	if err != nil {
		t.Fatalf("reg.LookupFile(\"a.proto\") failed with %v; want success", err)
	}
	if got, want := f.GoPkg.Path, "explicit/override/path"; got != want {
		t.Errorf("f.GoPkg.Path = %q; want %q (the explicit M-flag override must win over the synthesized placeholder)", got, want)
	}
}

func TestLoadOverriddenPackageName(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, `
		name: 'example.proto'
		package: 'example'
		options < go_package: 'example.com/xyz;pb' >
	`)
	file := reg.files["example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "example.com/xyz", Name: "pb"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestLoadWithStandalone(t *testing.T) {
	reg := NewRegistry()
	reg.SetStandalone(true)
	loadFile(t, reg, `
		name: 'example.proto'
		package: 'example'
		options < go_package: 'example.com/xyz;pb' >
	`)
	file := reg.files["example.proto"]
	if file == nil {
		t.Errorf("reg.files[%q] = nil; want non-nil", "example.proto")
		return
	}
	wantPkg := GoPackage{Path: "example.com/xyz", Name: "pb", Alias: "extPb"}
	if got, want := file.GoPkg, wantPkg; got != want {
		t.Errorf("file.GoPkg = %#v; want %#v", got, want)
	}
}

func TestUnboundExternalHTTPRules(t *testing.T) {
	reg := NewRegistry()
	methodName := ".example.ExampleService.Echo"
	reg.AddExternalHTTPRule(methodName, nil)
	assertStringSlice(t, "unbound external HTTP rules", reg.UnboundExternalHTTPRules(), []string{methodName})
	loadFile(t, reg, `
		name: "path/to/example.proto",
		package: "example"
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
		message_type <
			name: "StringMessage"
			field <
				name: "string"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
			>
		>
		service <
			name: "ExampleService"
			method <
				name: "Echo"
				input_type: "StringMessage"
				output_type: "StringMessage"
			>
		>
	`)
	assertStringSlice(t, "unbound external HTTP rules", reg.UnboundExternalHTTPRules(), []string{})
}

func TestRegisterOpenAPIOptions(t *testing.T) {
	codeReqText := `file_to_generate: 'a.proto'
	proto_file <
		name: 'a.proto'
		package: 'example.foo'
		options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
		message_type <
			name: 'ExampleMessage'
			field <
				name: 'str'
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				number: 1
			>
		>
		service <
			name: "AService"
			method <
				name: "Meth"
				input_type: "ExampleMessage"
				output_type: "ExampleMessage"
				options <
					[google.api.http] < post: "/v1/a" body: "*" >
				>
			>
		>
	>
	`
	var codeReq pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(codeReqText), &codeReq); err != nil {
		t.Fatalf("proto.UnmarshalText(%s, &file) failed with %v; want success", codeReqText, err)
	}

	for _, tcase := range []struct {
		options   *openapiconfig.OpenAPIOptions
		shouldErr bool
		desc      string
	}{
		{
			desc: "handle nil options",
		},
		{
			desc: "successfully add options if referenced entity exists",
			options: &openapiconfig.OpenAPIOptions{
				File: []*openapiconfig.OpenAPIFileOption{
					{
						File: "a.proto",
					},
				},
				Method: []*openapiconfig.OpenAPIMethodOption{
					{
						Method: "example.foo.AService.Meth",
					},
				},
				Message: []*openapiconfig.OpenAPIMessageOption{
					{
						Message: "example.foo.ExampleMessage",
					},
				},
				Service: []*openapiconfig.OpenAPIServiceOption{
					{
						Service: "example.foo.AService",
					},
				},
				Field: []*openapiconfig.OpenAPIFieldOption{
					{
						Field: "example.foo.ExampleMessage.str",
					},
				},
			},
		},
		{
			desc: "reject fully qualified names with leading \".\"",
			options: &openapiconfig.OpenAPIOptions{
				File: []*openapiconfig.OpenAPIFileOption{
					{
						File: "a.proto",
					},
				},
				Method: []*openapiconfig.OpenAPIMethodOption{
					{
						Method: ".example.foo.AService.Meth",
					},
				},
				Message: []*openapiconfig.OpenAPIMessageOption{
					{
						Message: ".example.foo.ExampleMessage",
					},
				},
				Service: []*openapiconfig.OpenAPIServiceOption{
					{
						Service: ".example.foo.AService",
					},
				},
				Field: []*openapiconfig.OpenAPIFieldOption{
					{
						Field: ".example.foo.ExampleMessage.str",
					},
				},
			},
			shouldErr: true,
		},
		{
			desc: "error if file does not exist",
			options: &openapiconfig.OpenAPIOptions{
				File: []*openapiconfig.OpenAPIFileOption{
					{
						File: "b.proto",
					},
				},
			},
			shouldErr: true,
		},
		{
			desc: "error if method does not exist",
			options: &openapiconfig.OpenAPIOptions{
				Method: []*openapiconfig.OpenAPIMethodOption{
					{
						Method: "example.foo.AService.Meth2",
					},
				},
			},
			shouldErr: true,
		},
		{
			desc: "error if message does not exist",
			options: &openapiconfig.OpenAPIOptions{
				Message: []*openapiconfig.OpenAPIMessageOption{
					{
						Message: "example.foo.NonexistentMessage",
					},
				},
			},
			shouldErr: true,
		},
		{
			desc: "error if service does not exist",
			options: &openapiconfig.OpenAPIOptions{
				Service: []*openapiconfig.OpenAPIServiceOption{
					{
						Service: "example.foo.AService1",
					},
				},
			},
			shouldErr: true,
		},
		{
			desc: "error if field does not exist",
			options: &openapiconfig.OpenAPIOptions{
				Field: []*openapiconfig.OpenAPIFieldOption{
					{
						Field: "example.foo.ExampleMessage.str1",
					},
				},
			},
			shouldErr: true,
		},
	} {
		t.Run(tcase.desc, func(t *testing.T) {
			reg := NewRegistry()
			loadFileWithCodeGeneratorRequest(t, reg, &codeReq)
			err := reg.RegisterOpenAPIOptions(tcase.options)
			if (err != nil) != tcase.shouldErr {
				t.Fatalf("got unexpected error: %s", err)
			}
		})
	}
}

func TestCheckDuplicateAnnotation(t *testing.T) {
	reg := NewRegistry()
	svc := &Service{}
	if err := reg.CheckDuplicateAnnotation("GET", "/v1/books", svc); err != nil {
		t.Fatalf("reg.CheckDuplicateAnnotation(GET, /v1/books) failed with %v; want success", err)
	}
	// Same path template with a different HTTP method is a distinct binding.
	if err := reg.CheckDuplicateAnnotation("POST", "/v1/books", svc); err != nil {
		t.Errorf("reg.CheckDuplicateAnnotation(POST, /v1/books) failed with %v; want success", err)
	}
	// Same method and path template in another service is not a duplicate.
	if err := reg.CheckDuplicateAnnotation("GET", "/v1/books", &Service{}); err != nil {
		t.Errorf("reg.CheckDuplicateAnnotation(GET, /v1/books) in another service failed with %v; want success", err)
	}
	if err := reg.CheckDuplicateAnnotation("GET", "/v1/books", svc); err == nil {
		t.Errorf("reg.CheckDuplicateAnnotation(GET, /v1/books) a second time succeeded; want a duplicate annotation error")
	}
}

func TestCheckDuplicateAnnotationOverlaps(t *testing.T) {
	for _, test := range []struct {
		first, second string
		overlap       bool
	}{
		{"/api/v1/users/{user_id}", "/api/v1/users/things", true},
		{"/users/{id}", "/users/{name}", true},
		{"/users/{id}", "/{name=users/*}", true},
		{"/{user}/repos/main", "/alice/repos/{repo}", true},
		{"/users/{id}", "/books/{name}", false},
		{"/users/{id}", "/users/{id}/logs", false},
		{"/", "/{id}", true},
		{"/", "/users", false},
		{"/users/{id}", "/users/{name=**}", true},
		{"/users/{id}/logs", "/{name=**}/logs", true},
		{"/users/{id}/logs", "/{name=**}/files", false},
		{"/users/{id=**}/logs", "/{name=**}/files", false},
		{"/users/{id=**}", "/{name=**}/logs", true},
		{"/users/{id}", "/users/{name}:get", false},
		{"/users/{id}:get", "/users/{name}:list", false},
		{"/v1/{id}:a:b", "/v1/{name}:b", true},
		{"/v1/{id}:a:b", "/v1/item:b", false},
		{"/v1/users/{id=**}:a:b", "/v1/users:a/{name=**}:b", true},
	} {
		for _, pair := range [][2]string{{test.first, test.second}, {test.second, test.first}} {
			reg := NewRegistry()
			reg.SetRejectAmbiguousRoutes(true)
			svc := &Service{}
			if err := reg.CheckDuplicateAnnotation("GET", pair[0], svc); err != nil {
				t.Fatal(err)
			}
			err := reg.CheckDuplicateAnnotation("GET", pair[1], svc)
			if test.overlap {
				if err == nil || !strings.Contains(err.Error(), pair[0]) || !strings.Contains(err.Error(), pair[1]) {
					t.Errorf("expected an error naming %q and %q, got %v", pair[0], pair[1], err)
				}
			} else if err != nil {
				t.Errorf("unexpected conflict: %v", err)
			}
		}
	}
}

func TestCheckDuplicateAnnotationScope(t *testing.T) {
	for _, strict := range []bool{false, true} {
		reg := NewRegistry()
		reg.SetRejectAmbiguousRoutes(true)
		reg.SetStrictDeepWildcard(strict)
		svc := &Service{}
		if err := reg.CheckDuplicateAnnotation("GET", "/v1/users/{id=**}:a:b", svc); err != nil {
			t.Fatal(err)
		}
		if err := reg.CheckDuplicateAnnotation("GET", "/v1/users:a/{name=**}:b", svc); (err != nil) == strict {
			t.Errorf("strict=%t: unexpected custom verb overlap: %v", strict, err)
		}
		if err := reg.CheckDuplicateAnnotation("GET", "/files", svc); err != nil {
			t.Fatal(err)
		}
		if err := reg.CheckDuplicateAnnotation("POST", "/{id}", svc); err != nil {
			t.Fatal(err)
		}
		if err := reg.CheckDuplicateAnnotation("GET", "/{id}", &Service{}); err != nil {
			t.Fatal(err)
		}
		if err := reg.CheckDuplicateAnnotation("GET", "/files/{path=**}", svc); (err != nil) == strict {
			t.Errorf("strict=%t: unexpected overlap result: %v", strict, err)
		}
	}

	reg := NewRegistry()
	svc := &Service{}
	for _, path := range []string{"/users/{id}", "/users/things"} {
		if err := reg.CheckDuplicateAnnotation("GET", path, svc); err != nil {
			t.Errorf("overlap check should be opt-in: %v", err)
		}
	}
}

func TestLoadPopulatesFieldMessage(t *testing.T) {
	const src = `
		file_to_generate: 'main.proto'
		proto_file <
			name: 'z_dep.proto'
			package: 'dep'
			syntax: 'proto3'
			options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/dep' >
			message_type <
				name: 'Dep'
				field <
					name: 'id'
					number: 1
					label: LABEL_OPTIONAL
					type: TYPE_STRING
				>
			>
		>
		proto_file <
			name: 'main.proto'
			package: 'example'
			dependency: 'z_dep.proto'
			options < go_package: 'github.com/grpc-ecosystem/grpc-gateway/runtime/internal/example' >
			message_type <
				name: 'Outer'
				field <
					name: 'str'
					number: 1
					label: LABEL_OPTIONAL
					type: TYPE_STRING
				>
				field <
					name: 'body'
					number: 2
					label: LABEL_OPTIONAL
					type: TYPE_MESSAGE
					type_name: '.example.Body'
				>
				field <
					name: 'dep'
					number: 3
					label: LABEL_OPTIONAL
					type: TYPE_MESSAGE
					type_name: '.dep.Dep'
				>
				field <
					name: 'untyped'
					number: 4
					label: LABEL_OPTIONAL
					type_name: '.example.Body'
				>
			>
			message_type <
				name: 'Body'
				field <
					name: 'name'
					number: 1
					label: LABEL_OPTIONAL
					type: TYPE_STRING
				>
			>
			service <
				name: 'ExampleService'
				method <
					name: 'Create'
					input_type: '.example.Outer'
					output_type: '.example.Body'
					options <
						[google.api.http] <
							post: '/v1/example'
							body: 'body'
						>
					>
				>
			>
		>
	`
	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(src), &req); err != nil {
		t.Fatalf("prototext.Unmarshal() failed with %v; want success", err)
	}
	reg := NewRegistry()
	if err := reg.Load(&req); err != nil {
		t.Fatalf("reg.Load() failed with %v; want success", err)
	}

	mustLookup := func(fqmn string) *Message {
		t.Helper()
		m, err := reg.LookupMsg("", fqmn)
		if err != nil {
			t.Fatalf("reg.LookupMsg(%q, %q) failed with %v", "", fqmn, err)
		}
		return m
	}

	outer := mustLookup(".example.Outer")
	body := mustLookup(".example.Body")
	dep := mustLookup(".dep.Dep")

	wantFields := map[string]*Message{
		"str":     nil,
		"body":    body,
		"dep":     dep,
		"untyped": body,
	}
	for _, f := range outer.Fields {
		want, ok := wantFields[f.GetName()]
		if !ok {
			t.Fatalf("unexpected field %q on Outer", f.GetName())
		}
		if f.FieldMessage != want {
			t.Errorf("Outer.%s.FieldMessage = %v; want %v", f.GetName(), f.FieldMessage, want)
		}
	}

	file, err := reg.LookupFile("main.proto")
	if err != nil {
		t.Fatalf("reg.LookupFile(%q) failed with %v", "main.proto", err)
	}
	bodyTarget := file.Services[0].Methods[0].Bindings[0].Body.FieldPath[0].Target
	if got := bodyTarget.FieldMessage; got != body {
		t.Errorf("Body.FieldPath[0].Target.FieldMessage = %v; want %v", got, body)
	}
}

func assertStringSlice(t *testing.T, message string, got, want []string) {
	if len(got) != len(want) {
		t.Errorf("%s = %#v len(%d); want %#v len(%d)", message, got, len(got), want, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s[%d] = %#v; want %#v", message, i, got[i], want[i])
		}
	}
}

func TestLoadUsesGoNamesOfProtocGenGo(t *testing.T) {
	reg := NewRegistry()
	loadFile(t, reg, `
		name: 'example.proto'
		package: 'example'
		syntax: 'proto3'
		options < go_package: 'example.com/example' >
		message_type <
			name: 'Request'
			field < name: 'descriptor' number: 1 label: LABEL_OPTIONAL type: TYPE_STRING >
			field < name: 'foo' number: 2 label: LABEL_OPTIONAL type: TYPE_STRING >
			field < name: 'get_foo' number: 3 label: LABEL_OPTIONAL type: TYPE_STRING >
			field < name: 'id' number: 4 label: LABEL_OPTIONAL type: TYPE_STRING oneof_index: 0 >
			field < name: 'email' number: 5 label: LABEL_OPTIONAL type: TYPE_STRING oneof_index: 0 >
			oneof_decl < name: 'string' >
			nested_type < name: 'Id' >
		>
	`)
	msg, err := reg.LookupMsg("", ".example.Request")
	if err != nil {
		t.Fatalf("reg.LookupMsg() failed with %v; want success", err)
	}
	for _, tc := range []struct{ field, assignable, getter string }{
		{"descriptor", "req.Descriptor_", "req.GetDescriptor_()"},
		{"foo", "req.Foo", "req.GetFoo()"},
		{"get_foo", "req.GetFoo_", "req.GetGetFoo_()"},
		{"id", "req.String_.(*Request_Id_).Id", "req.GetId()"},
		{"email", "req.String_.(*Request_Email).Email", "req.GetEmail()"},
	} {
		path, err := reg.resolveFieldPath(msg, tc.field, true)
		if err != nil {
			t.Fatalf("reg.resolveFieldPath(%q) failed with %v; want success", tc.field, err)
		}
		if got := FieldPath(path).AssignableExpr("req", "example.com/example"); got != tc.assignable {
			t.Errorf("AssignableExpr of %s = %q; want %q", tc.field, got, tc.assignable)
		}
		if got := FieldPath(path).GetterExpr("req"); got != tc.getter {
			t.Errorf("GetterExpr of %s = %q; want %q", tc.field, got, tc.getter)
		}
	}
}
