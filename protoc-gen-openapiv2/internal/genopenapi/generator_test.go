package genopenapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor/openapiconfig"
	"github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv2/internal/genopenapi"
	openapi_options "github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv2/options"
	"go.yaml.in/yaml/v4"

	"google.golang.org/genproto/googleapis/api/httpbody"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"google.golang.org/protobuf/types/pluginpb"
)

func TestGenerate_YAML(t *testing.T) {
	t.Parallel()

	req := &pluginpb.CodeGeneratorRequest{
		ProtoFile: []*descriptorpb.FileDescriptorProto{{
			Name:    proto.String("file.proto"),
			Package: proto.String("example"),
			Options: &descriptorpb.FileOptions{
				GoPackage: proto.String("goexample/v1;goexample"),
			},
		}},
		FileToGenerate: []string{
			"file.proto",
		},
	}

	resp := requireGenerate(t, req, genopenapi.FormatYAML, false, false, false)
	if len(resp) != 1 {
		t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
	}

	var p map[string]interface{}
	err := yaml.Unmarshal([]byte(resp[0].GetContent()), &p)
	if err != nil {
		t.Fatalf("failed to unmarshall yaml: %s", err)
	}
}

func TestGenerateExtension(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
				options: {
					[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: {
						description: "This is bar"
						extensions: {
							key: "x-go-default"
							value: {
								string_value: "0.5s"
							}
						}
					}
				}
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/v1/test"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format

		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, false, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			if !strings.Contains(content, "x-go-default") {
				t.Fatal("x-go-default not found in content message")
			}
		})
	}
}

func TestGenerateYAML(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		inputProtoText string
		wantYAML       string
	}{
		{
			// It tests https://github.com/grpc-ecosystem/grpc-gateway/issues/3557.
			name:           "path item object",
			inputProtoText: "testdata/generator/path_item_object.prototext",
			wantYAML:       "testdata/generator/path_item_object.swagger.yaml",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b, err := os.ReadFile(tt.inputProtoText)
			if err != nil {
				t.Fatal(err)
			}
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal(b, &req); err != nil {
				t.Fatal(err)
			}

			resp := requireGenerate(t, &req, genopenapi.FormatYAML, false, true, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}
			got := resp[0].GetContent()

			want, err := os.ReadFile(tt.wantYAML)
			if err != nil {
				t.Fatal(err)
			}
			diff := cmp.Diff(string(want), got)
			if diff != "" {
				t.Fatalf("content not match\n%s", diff)
			}
		})
	}
}

func requireGenerate(
	tb testing.TB,
	req *pluginpb.CodeGeneratorRequest,
	format genopenapi.Format,
	preserveRPCOrder bool,
	allowMerge bool,
	enableRpcAndFieldDeprecation bool,
) []*descriptor.ResponseFile {
	tb.Helper()

	reg := descriptor.NewRegistry()
	reg.SetPreserveRPCOrder(preserveRPCOrder)
	reg.SetAllowMerge(allowMerge)

	if enableRpcAndFieldDeprecation {
		reg.SetEnableFieldDeprecation(true)
		reg.SetEnableRpcDeprecation(true)
	}

	if err := reg.Load(req); err != nil {
		tb.Fatalf("failed to load request: %s", err)
	}

	var targets []*descriptor.File
	for _, target := range req.FileToGenerate {
		f, err := reg.LookupFile(target)
		if err != nil {
			tb.Fatalf("failed to lookup file: %s", err)
		}

		targets = append(targets, f)
	}

	g := genopenapi.New(reg, format)

	resp, err := g.Generate(targets)
	switch {
	case err != nil:
		tb.Fatalf("failed to generate targets: %s", err)
	case len(resp) != len(targets) && !allowMerge:
		tb.Fatalf("invalid count, expected: %d, actual: %d", len(targets), len(resp))
	}

	return resp
}

func TestGeneratedYAMLIndent(t *testing.T) {
	// It tests https://github.com/grpc-ecosystem/grpc-gateway/issues/2745.
	const in = `
	file_to_generate: "exampleproto/v1/exampleproto.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/exampleproto.proto"
		package: "repro"
		message_type: {
			name: "RollupRequest"
			field: {
				name: "type"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_ENUM
				type_name: ".repro.RollupType"
				json_name: "type"
			}
		}
		message_type: {
			name: "RollupResponse"
		}
		enum_type: {
			name: "RollupType"
			value: {
				name: "UNKNOWN_ROLLUP"
				number: 0
			}
			value: {
				name: "APPLE"
				number: 1
			}
			value: {
				name: "BANANA"
				number: 2
			}
			value: {
				name: "CARROT"
				number: 3
			}
		}
		service: {
			name: "Repro"
			method: {
				name: "GetRollup"
				input_type: ".repro.RollupRequest"
				output_type: ".repro.RollupResponse"
				options: {
					[google.api.http]: {
						get: "/rollup"
					}
				}
			}
		}
		options: {
			go_package: "repro/foobar"
		}
		source_code_info: {
			location: {
				path: 5
				path: 0
				path: 2
				path: 1
				span: 24
				span: 4
				span: 14
				leading_comments: " Apples are good\n"
			}
			location: {
				path: 5
				path: 0
				path: 2
				path: 3
				span: 28
				span: 4
				span: 15
				leading_comments: " Carrots are mediocre\n"
			}
		}
		syntax: "proto3"
	}
	`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	resp := requireGenerate(t, &req, genopenapi.FormatYAML, false, false, false)
	if len(resp) != 1 {
		t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
	}

	content := resp[0].GetContent()

	err := yaml.Unmarshal([]byte(content), map[string]interface{}{})
	if err != nil {
		t.Log(content)
		t.Fatalf("got invalid yaml: %s", err)
	}
}

func TestGenerateCommentsAfterEmptyService(t *testing.T) {
	t.Parallel()

	// The registry leaves the empty Placeholder service out of the file's
	// services, so BookService must not take Placeholder's comments.
	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Book"
		}
		service: {
			name: "Placeholder"
		}
		service: {
			name: "BookService"
			method: {
				name: "GetBook"
				input_type: ".example.v1.Book"
				output_type: ".example.v1.Book"
				options: {
					[google.api.http]: {
						get: "/v1/book"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
		source_code_info: {
			location: {
				path: 6
				path: 0
				span: 4
				span: 0
				span: 22
				leading_comments: " Placeholder service.\n"
			}
			location: {
				path: 6
				path: 1
				span: 7
				span: 0
				span: 12
				leading_comments: " Manages books.\n"
			}
			location: {
				path: 6
				path: 1
				path: 2
				path: 0
				span: 9
				span: 2
				span: 14
				leading_comments: " Gets a book.\n"
			}
		}
		syntax: "proto3"
	}
	`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal request: %s", err)
	}

	resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)
	if len(resp) != 1 {
		t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
	}

	var doc struct {
		Tags []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tags"`
		Paths map[string]map[string]struct {
			Summary string `json:"summary"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to unmarshal output: %s", err)
	}

	if len(doc.Tags) != 1 || doc.Tags[0].Name != "BookService" {
		t.Fatalf("tags = %+v, want one BookService tag", doc.Tags)
	}
	if got, want := doc.Tags[0].Description, "Manages books."; got != want {
		t.Errorf("BookService tag description = %q, want %q", got, want)
	}
	if got, want := doc.Paths["/v1/book"]["get"].Summary, "Gets a book."; got != want {
		t.Errorf("GetBook summary = %q, want %q", got, want)
	}
}

const commentsRequest = `
	file_to_generate: "library.proto"
	proto_file: {
		name: "library.proto"
		package: "example"
		message_type: {
			name: "GetBookRequest"
			field: { name: "id" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "id" }
			field: { name: "format" number: 2 label: LABEL_OPTIONAL type: TYPE_ENUM type_name: ".example.Format" json_name: "format" }
			field: { name: "shelf" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "shelf" options: {
				[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { description: "Kept" } } }
		}
		message_type: {
			name: "GetBookReply"
			field: { name: "book" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Book" json_name: "book" }
		}
		message_type: {
			name: "SaveBookRequest"
			field: { name: "book" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Book" json_name: "book" }
		}
		message_type: {
			name: "Book"
			field: { name: "name" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "name" }
			field: { name: "author" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "author" }
		}
		enum_type: { name: "Format" value: { name: "PDF" number: 0 } value: { name: "EPUB" number: 1 } options: {
			[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_enum]: { title: "Kept title" } } }
		service: {
			name: "Library"
			method: {
				name: "GetBook"
				input_type: ".example.GetBookRequest"
				output_type: ".example.GetBookReply"
				options: { [google.api.http]: { get: "/v1/shelves/{shelf}/books/{id}" response_body: "book" } }
			}
			method: {
				name: "SaveBook"
				input_type: ".example.SaveBookRequest"
				output_type: ".example.Book"
				options: { [google.api.http]: { post: "/v1/books" body: "book" } }
			}
			method: {
				name: "PatchBook"
				input_type: ".example.SaveBookRequest"
				output_type: ".example.Book"
				options: { [google.api.http]: { patch: "/v1/books/{book.name}" body: "*" } }
			}
		}
		options: { go_package: "github.com/example/x" }
		syntax: "proto3"
		source_code_info: {
			location: { path: [4, 0, 2, 0] span: [1, 2, 3] leading_comments: " Path parameter comment.\n" }
			location: { path: [4, 0, 2, 1] span: [1, 2, 3] leading_comments: " Query parameter comment.\n" }
			location: { path: [4, 0, 2, 2] span: [1, 2, 3] leading_comments: " Shelf comment.\n" }
			location: { path: [4, 1, 2, 0] span: [1, 2, 3] leading_comments: " Response body comment.\n" }
			location: { path: [4, 2, 2, 0] span: [1, 2, 3] leading_comments: " Body field comment.\n" }
			location: { path: [4, 3, 2, 1] span: [1, 2, 3] leading_comments: " Property comment.\n" }
			location: { path: [5, 0, 2, 1] span: [1, 2, 3] trailing_comments: " Enum value comment.\n" }
			location: { path: [6, 0, 2, 0] span: [1, 2, 3] leading_comments: " Method comment.\n" }
		}
	}`

func TestGenerateIgnoreComments(t *testing.T) {
	t.Parallel()

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(commentsRequest), &req); err != nil {
		t.Fatalf("failed to unmarshal request: %s", err)
	}

	generate := func(ignoreComments bool) string {
		reg := descriptor.NewRegistry()
		reg.SetIgnoreComments(ignoreComments)
		if err := reg.Load(&req); err != nil {
			t.Fatalf("failed to load request: %s", err)
		}
		f, err := reg.LookupFile("library.proto")
		if err != nil {
			t.Fatalf("failed to lookup file: %s", err)
		}
		resp, err := genopenapi.New(reg, genopenapi.FormatJSON).Generate([]*descriptor.File{f})
		if err != nil {
			t.Fatalf("failed to generate targets: %s", err)
		}
		if len(resp) != 1 {
			t.Fatalf("expected 1 response file, got %d", len(resp))
		}
		return resp[0].GetContent()
	}
	withComments, withoutComments := generate(false), generate(true)

	for _, place := range []string{"Path parameter", "Query parameter", "Response body", "Body field", "Property", "Enum value", "Method"} {
		t.Run(place, func(t *testing.T) {
			comment := place + " comment."
			if !strings.Contains(withComments, comment) {
				t.Errorf("missing %q with default options", comment)
			}
			if strings.Contains(withoutComments, comment) {
				t.Errorf("found %q with ignore_comments enabled", comment)
			}
		})
	}
	for _, want := range []string{`"description": "Kept"`, `"title": "Kept title"`} {
		if !strings.Contains(withoutComments, want) {
			t.Errorf("missing annotation %s with ignore_comments enabled", want)
		}
	}
}

func TestGenerateGoTemplates(t *testing.T) {
	t.Parallel()

	in := strings.ReplaceAll(commentsRequest, " comment.", " of {{.GetName}}.")
	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal request: %s", err)
	}

	generate := func(useGoTemplate bool) string {
		reg := descriptor.NewRegistry()
		reg.SetUseGoTemplate(useGoTemplate)
		if err := reg.Load(&req); err != nil {
			t.Fatalf("failed to load request: %s", err)
		}
		f, err := reg.LookupFile("library.proto")
		if err != nil {
			t.Fatalf("failed to lookup file: %s", err)
		}
		resp, err := genopenapi.New(reg, genopenapi.FormatJSON).Generate([]*descriptor.File{f})
		if err != nil {
			t.Fatalf("failed to generate targets: %s", err)
		}
		if len(resp) != 1 {
			t.Fatalf("expected 1 response file, got %d", len(resp))
		}
		return resp[0].GetContent()
	}
	rendered, raw := generate(true), generate(false)

	for place, name := range map[string]string{
		"Path parameter":  "id",
		"Query parameter": "GetBookRequest",
		"Response body":   "book",
		"Body field":      "book",
		"Property":        "author",
		"Enum value":      "Format",
		"Method":          "GetBook",
	} {
		t.Run(place, func(t *testing.T) {
			want := strings.Count(raw, place+" of {{.GetName}}.")
			if want == 0 {
				t.Fatal("missing comment with default options")
			}
			if got := strings.Count(rendered, place+" of "+name+"."); got != want {
				t.Errorf("found %d rendered comments with use_go_templates enabled, want %d", got, want)
			}
		})
	}
}

func TestGenerateRPCOrderPreserved(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, true, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/b/first", "/a/second", "/c/third"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}

}

func TestGenerateRPCOrderNotPreserved(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, false, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)
			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/a/second", "/b/first", "/c/third"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}

}

func TestGenerateRPCOrderPreservedMultipleServices(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestServiceOne"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/d/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/e/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
					}
				}
			}
		}
		service: {
			name: "TestServiceTwo"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/g/third"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, true, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/d/first", "/e/second", "/c/third", "/b/first", "/a/second", "/g/third"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOrderNotPreservedMultipleServices(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestServiceOne"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/d/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/e/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
					}
				}
			}
		}
		service: {
			name: "TestServiceTwo"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/g/third"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, false, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/d/first", "/e/second", "/c/third", "/b/first", "/a/second", "/g/third"}
			sort.Strings(expectedPaths)

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOrderPreservedMergeFiles(t *testing.T) {
	t.Parallel()

	const in1 = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/cpath"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/bpath"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/apath"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	const in2 = `
	file_to_generate: "exampleproto/v2/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v2/example.proto"
		package: "example.v2"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/f/fpath"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/e/epath"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/d/dpath"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v2;exampleproto"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest

	if err := prototext.Unmarshal([]byte(in1), &req1); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}
	if err := prototext.Unmarshal([]byte(in2), &req2); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	req1.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req1.FileToGenerate = append(req1.FileToGenerate, req2.FileToGenerate...)
	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req1, format, true, true, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/c/cpath", "/b/bpath", "/a/apath", "/f/fpath", "/e/epath", "/d/dpath"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOrderNotPreservedMergeFiles(t *testing.T) {
	t.Parallel()

	const in1 = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/cpath"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/bpath"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/apath"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	const in2 = `
	file_to_generate: "exampleproto/v2/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v2/example.proto"
		package: "example.v2"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/f/fpath"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/e/epath"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/d/dpath"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v2;exampleproto"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest

	if err := prototext.Unmarshal([]byte(in1), &req1); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}
	if err := prototext.Unmarshal([]byte(in2), &req2); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	req1.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req1.FileToGenerate = append(req1.FileToGenerate, req2.FileToGenerate...)
	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req1, format, false, true, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/c/cpath", "/b/bpath", "/a/apath", "/f/fpath", "/e/epath", "/d/dpath"}
			sort.Strings(expectedPaths)

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOrderPreservedAdditionalBindings(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
						additional_bindings {
							get: "/a/additional"
						}
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
						additional_bindings {
							get: "/z/zAdditional"
						}
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
						additional_bindings {
							get: "/b/bAdditional"
						}
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, true, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/b/first", "/a/additional", "/a/second", "/z/zAdditional", "/c/third", "/b/bAdditional"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOneOfFieldBodyAdditionalBindings(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			oneof_decl: {
				name: "foo"
			}
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
				oneof_index: 0
			}
			field: {
				name: "baz"
				number: 2
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
				oneof_index: 0
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						post: "/b/foo"
						body: "*"
						additional_bindings {
							post: "/b/foo/bar"
							body: "bar"
						}
						additional_bindings {
							post: "/b/foo/baz"
							body: "baz"
						}
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, true, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/b/foo", "/b/foo/bar", "/b/foo/baz"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}

			// The input message only contains oneof fields, so no other fields should be mapped to the query.
			if strings.Contains(content, "query") {
				t.Fatalf("Found query in content, expected not to find any")
			}
		})
	}
}

func TestGenerateRPCOrderNotPreservedAdditionalBindings(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
						additional_bindings {
							get: "/a/additional"
						}
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
						additional_bindings {
							get: "/z/zAdditional"
						}
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
						additional_bindings {
							get: "/b/bAdditional"
						}
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req, format, false, false, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/b/first", "/a/additional", "/a/second", "/z/zAdditional", "/c/third", "/b/bAdditional"}
			sort.Strings(expectedPaths)

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOrderPreservedMergeFilesAdditionalBindingsMultipleServices(t *testing.T) {
	t.Parallel()

	const in1 = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestServiceOne"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/d/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/e/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
					}
				}
			}
		}
		service: {
			name: "TestServiceTwo"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/g/third"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	const in2 = `
	file_to_generate: "exampleproto/v2/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v2/example.proto"
		package: "example.v2"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/b/bpath"
						additional_bindings {
							get: "/a/additional"
						}
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/a/apath"
						additional_bindings {
							get: "/z/zAdditional"
						}
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/c/cpath"
						additional_bindings {
							get: "/b/bAdditional"
						}
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v2;exampleproto"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest

	if err := prototext.Unmarshal([]byte(in1), &req1); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}
	if err := prototext.Unmarshal([]byte(in2), &req2); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	req1.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req1.FileToGenerate = append(req1.FileToGenerate, req2.FileToGenerate...)
	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req1, format, true, true, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/d/first", "/e/second", "/c/third",
				"/b/first", "/a/second", "/g/third", "/b/bpath", "/a/additional",
				"/a/apath", "/z/zAdditional", "/c/cpath", "/b/bAdditional"}

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

func TestGenerateRPCOrderNotPreservedMergeFilesAdditionalBindingsMultipleServices(t *testing.T) {
	t.Parallel()

	const in1 = `
	file_to_generate: "exampleproto/v1/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestServiceOne"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/d/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/e/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/c/third"
					}
				}
			}
		}
		service: {
			name: "TestServiceTwo"
			method: {
				name: "Test1"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/b/first"
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/a/second"
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v1.Foo"
				output_type: ".example.v1.Foo"
				options: {
					[google.api.http]: {
						get: "/g/third"
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v1;exampleproto"
		}
	}`

	const in2 = `
	file_to_generate: "exampleproto/v2/example.proto"
	parameter: "output_format=yaml,allow_delete_body=true"
	proto_file: {
		name: "exampleproto/v2/example.proto"
		package: "example.v2"
		message_type: {
			name: "Foo"
			field: {
				name: "bar"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "bar"
			}
		}
		service: {
			name: "TestService"
			method: {
				name: "Test1"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/b/bpath"
						additional_bindings {
							get: "/a/additional"
						}
					}
				}
			}
			method: {
				name: "Test2"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/a/apath"
						additional_bindings {
							get: "/z/zAdditional"
						}
					}
				}
			}
			method: {
				name: "Test3"
				input_type: ".example.v2.Foo"
				output_type: ".example.v2.Foo"
				options: {
					[google.api.http]: {
						get: "/c/cpath"
						additional_bindings {
							get: "/b/bAdditional"
						}
					}
				}
			}
		}
		options: {
			go_package: "exampleproto/v2;exampleproto"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest

	if err := prototext.Unmarshal([]byte(in1), &req1); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}
	if err := prototext.Unmarshal([]byte(in2), &req2); err != nil {
		t.Fatalf("failed to marshall yaml: %s", err)
	}

	req1.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req1.FileToGenerate = append(req1.FileToGenerate, req2.FileToGenerate...)
	formats := [...]genopenapi.Format{
		genopenapi.FormatJSON,
		genopenapi.FormatYAML,
	}

	for _, format := range formats {
		format := format
		t.Run(string(format), func(t *testing.T) {
			t.Parallel()

			resp := requireGenerate(t, &req1, format, false, true, false)
			if len(resp) != 1 {
				t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
			}

			content := resp[0].GetContent()

			t.Log(content)

			contentsSlice := strings.Fields(content)
			expectedPaths := []string{"/d/first", "/e/second", "/c/third",
				"/b/first", "/a/second", "/g/third", "/b/bpath", "/a/additional",
				"/a/apath", "/z/zAdditional", "/c/cpath", "/b/bAdditional"}
			sort.Strings(expectedPaths)

			foundPaths := []string{}
			for _, contentValue := range contentsSlice {
				findExpectedPaths(&foundPaths, expectedPaths, contentValue)
			}

			if allPresent := reflect.DeepEqual(foundPaths, expectedPaths); !allPresent {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, expectedPaths)
			}
		})
	}
}

// Tries to find expected paths from a provided substring and store them in the foundPaths
// slice.
func findExpectedPaths(foundPaths *[]string, expectedPaths []string, potentialPath string) {
	seenPaths := map[string]struct{}{}

	// foundPaths may not be empty when this function is called multiple times,
	// so we add them to seenPaths map to avoid duplicates.
	for _, path := range *foundPaths {
		seenPaths[path] = struct{}{}
	}

	for _, path := range expectedPaths {
		_, pathAlreadySeen := seenPaths[path]
		if strings.Contains(potentialPath, path) && !pathAlreadySeen {
			*foundPaths = append(*foundPaths, path)
			seenPaths[path] = struct{}{}
		}
	}
}

func TestFindExpectedPaths(t *testing.T) {
	t.Parallel()

	testCases := [...]struct {
		testName           string
		requiredPaths      []string
		potentialPath      string
		expectedPathsFound []string
	}{
		{
			testName:           "One potential path present",
			requiredPaths:      []string{"/d/first", "/e/second", "/c/third", "/b/first"},
			potentialPath:      "[{\"path: \"/d/first\"",
			expectedPathsFound: []string{"/d/first"},
		},
		{
			testName:           "No potential Paths present",
			requiredPaths:      []string{"/d/first", "/e/second", "/c/third", "/b/first"},
			potentialPath:      "[{\"path: \"/z/zpath\"",
			expectedPathsFound: []string{},
		},
		{
			testName:           "Multiple potential paths present",
			requiredPaths:      []string{"/d/first", "/e/second", "/c/third", "/b/first", "/d/first"},
			potentialPath:      "[{\"path: \"/d/first\"someData\"/c/third\"someData\"/b/third\"",
			expectedPathsFound: []string{"/d/first", "/c/third"},
		},
	}

	for _, tc := range testCases {
		tc := tc

		t.Run(tc.testName, func(t *testing.T) {
			t.Parallel()

			foundPaths := []string{}
			findExpectedPaths(&foundPaths, tc.requiredPaths, tc.potentialPath)
			if correctPathsFound := reflect.DeepEqual(foundPaths, tc.expectedPathsFound); !correctPathsFound {
				t.Fatalf("Found paths differed from expected paths. Got: %#v, want %#v", foundPaths, tc.expectedPathsFound)
			}
		})
	}
}

func TestGenerateXGoType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		inputProtoText string
		wantYAML       string
	}{
		{
			name:           "x-go-type extension",
			inputProtoText: "testdata/generator/x_go_type.prototext",
			wantYAML:       "testdata/generator/x_go_type.swagger.yaml",
		},
		{
			name:           "x-go-type extension with openapiv2_schema options",
			inputProtoText: "testdata/generator/x_go_type_schema_options.prototext",
			wantYAML:       "testdata/generator/x_go_type_schema_options.swagger.yaml",
		},
		{
			name:           "x-go-type extension with nested messages",
			inputProtoText: "testdata/generator/x_go_type_nested.prototext",
			wantYAML:       "testdata/generator/x_go_type_nested.swagger.yaml",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b, err := os.ReadFile(tt.inputProtoText)
			if err != nil {
				t.Fatal(err)
			}
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal(b, &req); err != nil {
				t.Fatal(err)
			}

			reg := descriptor.NewRegistry()
			reg.SetGenerateXGoType(true)
			if err := reg.Load(&req); err != nil {
				t.Fatalf("failed to load request: %s", err)
			}

			var targets []*descriptor.File
			for _, target := range req.FileToGenerate {
				f, err := reg.LookupFile(target)
				if err != nil {
					t.Fatalf("failed to lookup file: %s", err)
				}
				targets = append(targets, f)
			}

			g := genopenapi.New(reg, genopenapi.FormatYAML)
			resp, err := g.Generate(targets)
			if err != nil {
				t.Fatalf("failed to generate: %s", err)
			}

			if len(resp) != 1 {
				t.Fatalf("expected 1 file, got %d", len(resp))
			}

			want, err := os.ReadFile(tt.wantYAML)
			if err != nil {
				t.Fatal(err)
			}

			var gotMap, wantMap map[string]interface{}
			if err := yaml.Unmarshal([]byte(resp[0].GetContent()), &gotMap); err != nil {
				t.Fatalf("failed to unmarshal generated YAML: %v", err)
			}
			if err := yaml.Unmarshal(want, &wantMap); err != nil {
				t.Fatalf("failed to unmarshal expected YAML: %v", err)
			}

			gotYAML, err := yaml.Marshal(gotMap)
			if err != nil {
				t.Fatalf("failed to marshal got YAML: %v", err)
			}
			wantYAML, err := yaml.Marshal(wantMap)
			if err != nil {
				t.Fatalf("failed to marshal want YAML: %v", err)
			}

			if !bytes.Equal(gotYAML, wantYAML) {
				t.Errorf("YAMLs don't match:\ngot:\n%s\nwant:\n%s", gotYAML, wantYAML)
			}
		})
	}
}

// TestIssue5684_UnusedMethodsNotInOpenAPI tests that methods without HTTP bindings
// do not appear in the OpenAPI definitions.
// See https://github.com/grpc-ecosystem/grpc-gateway/issues/5684
func TestIssue5684_UnusedMethodsNotInOpenAPI(t *testing.T) {
	t.Parallel()

	// Create a proto definition similar to the issue report:
	// - Service with two methods: Add (no HTTP binding) and Show (with HTTP binding)
	// - Only Show should appear in the OpenAPI output
	// - AddRequest and AddResponse should NOT appear in definitions
	const in = `
	file_to_generate: "account/account.proto"
	proto_file: {
		name: "account/account.proto"
		package: "account"

		message_type: {
			name: "Money"
			field: {
				name: "amount"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_INT64
				json_name: "amount"
			}
		}

		message_type: {
			name: "AddRequest"
			field: {
				name: "money"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: ".account.Money"
				json_name: "money"
			}
		}

		message_type: {
			name: "AddResponse"
		}

		message_type: {
			name: "ShowRequest"
		}

		message_type: {
			name: "ShowResponse"
			field: {
				name: "money"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: ".account.Money"
				json_name: "money"
			}
		}

		service: {
			name: "AccountService"
			method: {
				name: "Add"
				input_type: ".account.AddRequest"
				output_type: ".account.AddResponse"
			}
			method: {
				name: "Show"
				input_type: ".account.ShowRequest"
				output_type: ".account.ShowResponse"
				options: {
					[google.api.http]: {
						get: "/v1/account"
					}
				}
			}
		}

		options: {
			go_package: "accounts/pkg/account;account"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal proto: %v", err)
	}

	resp := requireGenerate(t, &req, genopenapi.FormatYAML, false, false, false)
	if len(resp) != 1 {
		t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
	}

	var openAPIDoc map[string]interface{}
	if err := yaml.Unmarshal([]byte(resp[0].GetContent()), &openAPIDoc); err != nil {
		t.Fatalf("failed to parse OpenAPI YAML: %v", err)
	}

	definitions, ok := openAPIDoc["definitions"].(map[string]interface{})
	if !ok {
		t.Fatalf("no definitions found in OpenAPI document")
	}

	if _, exists := definitions["accountAddRequest"]; exists {
		t.Error("accountAddRequest found in definitions, but should be excluded (Add method has no HTTP binding)")
	}

	if _, exists := definitions["accountAddResponse"]; exists {
		t.Error("accountAddResponse found in definitions, but should be excluded (Add method has no HTTP binding)")
	}

	if _, exists := definitions["accountShowResponse"]; !exists {
		t.Error("accountShowResponse not found in definitions, but should be included (Show method has HTTP binding)")
	}

	if _, exists := definitions["accountMoney"]; !exists {
		t.Error("accountMoney not found in definitions, but should be included (referenced by ShowResponse)")
	}

	paths, ok := openAPIDoc["paths"].(map[string]interface{})
	if !ok {
		t.Fatalf("no paths found in OpenAPI document")
	}

	if _, exists := paths["/v1/account"]; !exists {
		t.Error("/v1/account path not found, but should be included (Show method)")
	}

	if len(paths) != 1 {
		t.Errorf("expected exactly 1 path, got %d paths", len(paths))
	}
}

func TestGenerateParameterBounds(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "item.proto"
	proto_file: {
		name: "item.proto"
		package: "example"
		dependency: "google/protobuf/wrappers.proto"
		message_type: {
			name: "GetItemRequest"
			field: { name: "id" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "id" options: {
				[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { min_length: 1 max_length: 200 } } }
			field: { name: "limit" number: 2 label: LABEL_OPTIONAL type: TYPE_INT32 json_name: "limit" options: {
				[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { minimum: 0 maximum: 100 exclusive_minimum: true exclusive_maximum: true multiple_of: 10 } } }
			field: { name: "alias" number: 3 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".google.protobuf.StringValue" json_name: "alias" options: {
				[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { min_length: 2 max_length: 5 } } }
			field: { name: "tags" number: 4 label: LABEL_REPEATED type: TYPE_STRING json_name: "tags" options: {
				[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { min_length: 3 max_length: 19 } } }
			field: { name: "plain" number: 5 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "plain" }
		}
		message_type: { name: "Item" }
		service: {
			name: "ItemService"
			method: {
				name: "GetItem"
				input_type: ".example.GetItemRequest"
				output_type: ".example.Item"
				options: { [google.api.http]: {
					get: "/items/{id}/{limit}/{alias}"
					additional_bindings: { get: "/items" }
				} }
			}
		}
		options: { go_package: "github.com/example/x" }
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal input: %s", err)
	}
	req.ProtoFile = append([]*descriptorpb.FileDescriptorProto{
		protodesc.ToFileDescriptorProto(wrapperspb.File_google_protobuf_wrappers_proto),
	}, req.ProtoFile...)

	type bounds struct {
		MinLength        *int     `json:"minLength" yaml:"minLength"`
		MaxLength        *int     `json:"maxLength" yaml:"maxLength"`
		Minimum          *float64 `json:"minimum" yaml:"minimum"`
		Maximum          *float64 `json:"maximum" yaml:"maximum"`
		ExclusiveMinimum bool     `json:"exclusiveMinimum" yaml:"exclusiveMinimum"`
		ExclusiveMaximum bool     `json:"exclusiveMaximum" yaml:"exclusiveMaximum"`
		MultipleOf       float64  `json:"multipleOf" yaml:"multipleOf"`
	}
	length := func(minLength, maxLength int) bounds {
		return bounds{MinLength: &minLength, MaxLength: &maxLength}
	}
	minimum, maximum := 0.0, 100.0
	number := bounds{Minimum: &minimum, Maximum: &maximum, ExclusiveMinimum: true, ExclusiveMaximum: true, MultipleOf: 10}
	type parameter struct {
		Bounds bounds
		Items  *bounds
	}
	items := length(3, 19)
	want := map[string]parameter{
		"/items/{id}/{limit}/{alias} id":    {Bounds: length(1, 200)},
		"/items/{id}/{limit}/{alias} limit": {Bounds: number},
		"/items/{id}/{limit}/{alias} alias": {Bounds: length(2, 5)},
		"/items/{id}/{limit}/{alias} tags":  {Items: &items},
		"/items/{id}/{limit}/{alias} plain": {},
		"/items id":                         {Bounds: length(1, 200)},
		"/items limit":                      {Bounds: number},
		"/items alias":                      {Bounds: length(2, 5)},
		"/items tags":                       {Items: &items},
		"/items plain":                      {},
	}

	for format, unmarshal := range map[genopenapi.Format]func([]byte, any) error{
		genopenapi.FormatJSON: json.Unmarshal,
		genopenapi.FormatYAML: func(b []byte, v any) error { return yaml.Unmarshal(b, v) },
	} {
		t.Run(string(format), func(t *testing.T) {
			resp := requireGenerate(t, &req, format, false, false, false)

			var doc struct {
				Paths map[string]map[string]struct {
					Parameters []struct {
						Name   string
						bounds `yaml:",inline"`
						Items  *bounds
					}
				}
			}
			if err := unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}

			got := map[string]parameter{}
			for path, item := range doc.Paths {
				for _, p := range item["get"].Parameters {
					got[path+" "+p.Name] = parameter{p.bounds, p.Items}
				}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("parameter bounds mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGenerateTypedDefaults(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, field, option string
		query, path         string
	}{
		{"int32", `type: TYPE_INT32`, `default: "20"`, `20`, `20`},
		{"not a number", `type: TYPE_INT32`, `default: "0x10"`, `"0x10"`, `"0x10"`},
		{"float", `type: TYPE_FLOAT`, `default: "0.2"`, `0.2`, `0.2`},
		{"bool", `type: TYPE_BOOL`, `default: "false"`, `false`, `false`},
		{"not a boolean", `type: TYPE_BOOL`, `default: "True"`, `"True"`, `"True"`},
		{"string", `type: TYPE_STRING`, `default: "20"`, `"20"`, `"20"`},
		{"int64", `type: TYPE_INT64`, `default: "42"`, `"42"`, `"42"`},
		// The type option does not apply to a path parameter, which stays a string.
		{"int64 as integer", `type: TYPE_INT64`, `default: "42" type: INTEGER`, `42`, `"42"`},
		{"repeated int32", `type: TYPE_INT32 label: LABEL_REPEATED`, `default: "20"`, `20`, ``},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := fmt.Sprintf(`
			file_to_generate: "item.proto"
			proto_file: {
				name: "item.proto"
				package: "example"
				message_type: {
					name: "Item"
					field: { name: "value" number: 1 json_name: "value" %s options: {
						[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { %s } } }
				}
				service: {
					name: "ItemService"
					method: {
						name: "GetItem"
						input_type: ".example.Item"
						output_type: ".example.Item"
						options: { [google.api.http]: {
							get: "/items"
							additional_bindings: { get: "/items/{value}" }
						} }
					}
				}
				options: { go_package: "github.com/example/x" }
			}`, tt.field, tt.option)
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal([]byte(in), &req); err != nil {
				t.Fatalf("failed to unmarshal input: %s", err)
			}
			resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

			var doc struct {
				Paths map[string]struct {
					Get struct {
						Parameters []struct {
							Default json.RawMessage
							Items   struct{ Default json.RawMessage }
						}
					}
				}
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}
			for path, want := range map[string]string{"/items": tt.query, "/items/{value}": tt.path} {
				param := doc.Paths[path].Get.Parameters[0]
				if got := string(param.Default) + string(param.Items.Default); got != want {
					t.Errorf("default in %s: got %s, want %s", path, got, want)
				}
			}
		})
	}
}

func TestGenerateEnumFieldDefaults(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, option      string
		enumsAsInts       bool
		want, wantInItems string
	}{
		{"name", `default: "NEWEST"`, false, `"NEWEST"`, `"NEWEST"`},
		{"no default", `description: "The order."`, false, `"ORDER_UNSPECIFIED"`, ``},
		{"name as int", `default: "NEWEST"`, true, `1`, `1`},
		{"number as int", `default: "1"`, true, `1`, `1`},
		{"no default as int", `description: "The order."`, true, `0`, ``},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := fmt.Sprintf(`
			file_to_generate: "item.proto"
			proto_file: {
				name: "item.proto"
				package: "example"
				message_type: {
					name: "ListItemsRequest"
					field: { name: "order" number: 1 json_name: "order" type: TYPE_ENUM type_name: ".example.Order" options: {
						[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { %[1]s } } }
					field: { name: "orders" number: 2 json_name: "orders" type: TYPE_ENUM type_name: ".example.Order" label: LABEL_REPEATED options: {
						[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { %[1]s } } }
				}
				enum_type: {
					name: "Order"
					value: { name: "ORDER_UNSPECIFIED" number: 0 }
					value: { name: "NEWEST" number: 1 }
				}
				service: {
					name: "ItemService"
					method: {
						name: "ListItems"
						input_type: ".example.ListItemsRequest"
						output_type: ".example.ListItemsRequest"
						options: { [google.api.http]: {
							get: "/items"
							additional_bindings: { get: "/items/{order}" }
						} }
					}
				}
				options: { go_package: "github.com/example/x" }
			}`, tt.option)
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal([]byte(in), &req); err != nil {
				t.Fatalf("failed to unmarshal input: %s", err)
			}
			reg := descriptor.NewRegistry()
			reg.SetEnumsAsInts(tt.enumsAsInts)
			if err := reg.Load(&req); err != nil {
				t.Fatalf("failed to load request: %s", err)
			}
			file, err := reg.LookupFile("item.proto")
			if err != nil {
				t.Fatalf("failed to lookup file: %s", err)
			}
			resp, err := genopenapi.New(reg, genopenapi.FormatJSON).Generate([]*descriptor.File{file})
			if err != nil {
				t.Fatalf("failed to generate: %s", err)
			}

			var doc struct {
				Paths map[string]struct {
					Get struct {
						Parameters []struct {
							Default json.RawMessage
							Items   struct{ Default json.RawMessage }
						}
					}
				}
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}
			params := doc.Paths["/items"].Get.Parameters
			if got := string(params[0].Default); got != tt.want {
				t.Errorf("default of the query parameter: got %s, want %s", got, tt.want)
			}
			if got := string(params[1].Items.Default); got != tt.wantInItems {
				t.Errorf("default of the repeated query parameter: got %s, want %s", got, tt.wantInItems)
			}
			// A path parameter has no default unless the options set one.
			wantInPath := tt.want
			if tt.wantInItems == "" {
				wantInPath = ""
			}
			if got := string(doc.Paths["/items/{order}"].Get.Parameters[0].Default); got != wantInPath {
				t.Errorf("default of the path parameter: got %s, want %s", got, wantInPath)
			}
		})
	}
}

// TestGenerateMergeFilesWithBodyAndPathParams tests issue #6274:
// When processing multiple proto files where one file has messages (no services)
// and another has services with body:"*" and path params, the generator should
// not panic when looking up method FQNs for body definitions.
func TestGenerateMergeFilesWithBodyAndPathParams(t *testing.T) {
	t.Parallel()

	// File 1: messages.proto - defines messages but no services
	const messagesProto = `
	file_to_generate: "example/messages.proto"
	proto_file: {
		name: "example/messages.proto"
		package: "example"
		message_type: {
			name: "Item"
			field: {
				name: "id"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "id"
			}
			field: {
				name: "name"
				number: 2
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "name"
			}
		}
		message_type: {
			name: "CreateItemRequest"
			field: {
				name: "parent"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "parent"
			}
			field: {
				name: "item"
				number: 2
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: ".example.Item"
				json_name: "item"
			}
		}
		message_type: {
			name: "CreateItemResponse"
			field: {
				name: "item"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: ".example.Item"
				json_name: "item"
			}
		}
		options: {
			go_package: "github.com/example/v1;example"
		}
	}`

	// File 2: service.proto - defines a service with body:"*" and path params
	const serviceProto = `
	file_to_generate: "example/service.proto"
	proto_file: {
		name: "example/service.proto"
		package: "example"
		dependency: "example/messages.proto"
		service: {
			name: "ItemService"
			method: {
				name: "CreateItem"
				input_type: ".example.CreateItemRequest"
				output_type: ".example.CreateItemResponse"
				options: {
					[google.api.http]: {
						post: "/v1/{parent=projects/*}/items"
						body: "*"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/v1;example"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(messagesProto), &req1); err != nil {
		t.Fatalf("failed to unmarshal messages proto: %s", err)
	}
	if err := prototext.Unmarshal([]byte(serviceProto), &req2); err != nil {
		t.Fatalf("failed to unmarshal service proto: %s", err)
	}

	// Combine into a single request with both files as targets
	req1.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req1.FileToGenerate = append(req1.FileToGenerate, req2.FileToGenerate...)

	// This should not panic - the bug was that processing messages.proto first
	// would build a cache without method FQNs, causing service.proto to panic
	// when looking up method FQNs for body:"*" with path params.
	resp := requireGenerate(t, &req1, genopenapi.FormatJSON, false, false, false)

	// We expect 2 files (one per proto file)
	if len(resp) != 2 {
		t.Fatalf("expected 2 response files, got %d", len(resp))
	}

	// Verify the service file has the expected structure
	var foundService bool
	for _, r := range resp {
		if strings.Contains(r.GetName(), "service") {
			foundService = true
			content := r.GetContent()

			// Verify the body definition was created
			if !strings.Contains(content, "ItemServiceCreateItemBody") {
				t.Errorf("expected ItemServiceCreateItemBody definition, not found in output:\n%s", content)
			}
		}
	}

	if !foundService {
		t.Error("service.proto output not found in response")
	}
}

func TestGenerateLegacyNamingKeepsRequestAndResponseApart(t *testing.T) {
	t.Parallel()

	// With legacy naming, the messages .x.B.C and .BC are both "BC". The
	// request body and the response must still use two different definitions.
	const in = `
	file_to_generate: "x/a.proto"
	proto_file: {
		name: "bc.proto"
		message_type: {
			name: "BC"
		}
		options: {
			go_package: "github.com/example/bc"
		}
	}
	proto_file: {
		name: "x/a.proto"
		package: "x"
		dependency: "bc.proto"
		message_type: {
			name: "B"
			nested_type: {
				name: "C"
			}
		}
		service: {
			name: "A"
			method: {
				name: "Y"
				input_type: ".x.B.C"
				output_type: ".BC"
				options: {
					[google.api.http]: {
						post: "/y"
						body: "*"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/x"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal input: %s", err)
	}
	resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

	type schema struct {
		Ref string `json:"$ref"`
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				In     string
				Schema schema
			}
			Responses map[string]struct{ Schema schema }
		}
	}
	if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to parse output: %s", err)
	}
	op := doc.Paths["/y"]["post"]
	var bodyRef string
	for _, p := range op.Parameters {
		if p.In == "body" {
			bodyRef = p.Schema.Ref
		}
	}
	if respRef := op.Responses["200"].Schema.Ref; bodyRef == "" || bodyRef == respRef {
		t.Errorf("request body schema %q, response schema %q: want two different definitions", bodyRef, respRef)
	}
}

func TestGenerateMergeFilesUsesOpenAPIConfigurationFileOptions(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "example/a.proto"
	file_to_generate: "example/b.proto"
	proto_file: {
		name: "example/a.proto"
		package: "example"
		message_type: {
			name: "Empty"
		}
		service: {
			name: "AService"
			method: {
				name: "Get"
				input_type: ".example.Empty"
				output_type: ".example.Empty"
				options: {
					[google.api.http]: {
						get: "/v1/a"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/v1;example"
		}
	}
	proto_file: {
		name: "example/b.proto"
		package: "example"
		dependency: "example/a.proto"
		service: {
			name: "BService"
			method: {
				name: "Get"
				input_type: ".example.Empty"
				output_type: ".example.Empty"
				options: {
					[google.api.http]: {
						get: "/v1/b"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/v1;example"
		}
	}`

	bOption := &openapi_options.Swagger{
		Info: &openapi_options.Info{
			Title:   "Merged API",
			Version: "v1",
		},
	}

	tests := []struct {
		name string
		opts *openapiconfig.OpenAPIOptions
	}{
		{
			name: "only second file configured",
			opts: &openapiconfig.OpenAPIOptions{
				File: []*openapiconfig.OpenAPIFileOption{
					{File: "example/b.proto", Option: bOption},
				},
			},
		},
		{
			name: "first file listed without options",
			opts: &openapiconfig.OpenAPIOptions{
				File: []*openapiconfig.OpenAPIFileOption{
					{File: "example/a.proto"},
					{File: "example/b.proto", Option: bOption},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal([]byte(in), &req); err != nil {
				t.Fatalf("failed to unmarshal request: %s", err)
			}

			reg := descriptor.NewRegistry()
			reg.SetAllowMerge(true)
			reg.SetMergeFileName("apidocs")
			if err := reg.Load(&req); err != nil {
				t.Fatalf("failed to load request: %s", err)
			}
			if err := reg.RegisterOpenAPIOptions(tt.opts); err != nil {
				t.Fatalf("failed to register OpenAPI options: %s", err)
			}

			var targets []*descriptor.File
			for _, target := range req.FileToGenerate {
				f, err := reg.LookupFile(target)
				if err != nil {
					t.Fatalf("failed to lookup file: %s", err)
				}
				targets = append(targets, f)
			}

			resp, err := genopenapi.New(reg, genopenapi.FormatJSON).Generate(targets)
			if err != nil {
				t.Fatalf("failed to generate targets: %s", err)
			}
			if len(resp) != 1 {
				t.Fatalf("expected 1 response file, got %d", len(resp))
			}

			var got struct {
				Info struct {
					Title   string `json:"title"`
					Version string `json:"version"`
				} `json:"info"`
				Paths map[string]any `json:"paths"`
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &got); err != nil {
				t.Fatalf("failed to unmarshal output: %s", err)
			}
			if got.Info.Title != "Merged API" || got.Info.Version != "v1" {
				t.Errorf("info = %+v, want title %q and version %q", got.Info, "Merged API", "v1")
			}
			for _, path := range []string{"/v1/a", "/v1/b"} {
				if _, ok := got.Paths[path]; !ok {
					t.Errorf("path %q missing from merged output", path)
				}
			}
		})
	}
}

// requireGenerateWithNamingStrategy is a helper that allows setting the naming strategy
func requireGenerateWithNamingStrategy(
	tb testing.TB,
	req *pluginpb.CodeGeneratorRequest,
	format genopenapi.Format,
	preserveRPCOrder bool,
	allowMerge bool,
	namingStrategy string,
) []*descriptor.ResponseFile {
	tb.Helper()

	reg := descriptor.NewRegistry()
	reg.SetPreserveRPCOrder(preserveRPCOrder)
	reg.SetAllowMerge(allowMerge)
	reg.SetOpenAPINamingStrategy(namingStrategy)

	if err := reg.Load(req); err != nil {
		tb.Fatalf("failed to load request: %s", err)
	}

	var targets []*descriptor.File
	for _, target := range req.FileToGenerate {
		f, err := reg.LookupFile(target)
		if err != nil {
			tb.Fatalf("failed to lookup file: %s", err)
		}

		targets = append(targets, f)
	}

	g := genopenapi.New(reg, format)

	resp, err := g.Generate(targets)
	switch {
	case err != nil:
		tb.Fatalf("failed to generate targets: %s", err)
	case len(resp) != len(targets) && !allowMerge:
		tb.Fatalf("invalid count, expected: %d, actual: %d", len(targets), len(resp))
	}

	return resp
}

func TestGenerateMergeFilesKeepsOperationIDsUnique(t *testing.T) {
	t.Parallel()

	file := func(version, services string) string {
		return fmt.Sprintf(`
	file_to_generate: "user/%[1]s/user.proto"
	proto_file: {
		name: "user/%[1]s/user.proto"
		package: "user.%[1]s"
		syntax: "proto3"
		message_type: { name: "Empty" }
		options: { go_package: "example.com/user/%[1]s;user%[1]s" }
		%[2]s
	}`, version, services)
	}
	service := func(version, name string, methods ...string) string {
		return fmt.Sprintf("service: { name: %q %s }", name, strings.NewReplacer("VERSION", version, "SERVICE", name).Replace(strings.Join(methods, " ")))
	}
	method := func(name, options string) string {
		return fmt.Sprintf(`method: {
			name: %[1]q
			input_type: ".user.VERSION.Empty"
			output_type: ".user.VERSION.Empty"
			options: { [google.api.http]: { get: "/VERSION/SERVICE/%[1]s" additional_bindings: { get: "/VERSION/SERVICE/%[1]s/alias" } } %[2]s }
		}`, name, options)
	}
	const operationID = `[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_operation]: { operation_id: "LookUpUser" }`

	in := file("v1", service("v1", "UserService", method("Get", ""), method("Find", ""), method("LookUp", operationID))) +
		file("v2", service("v2", "UserService", method("Get", ""), method("List", ""), method("LookUp", ""))+
			service("v2", "GroupService", method("Get", "")))

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal request: %s", err)
	}
	resp := requireGenerate(t, &req, genopenapi.FormatJSON, true, true, false)
	if len(resp) != 1 {
		t.Fatalf("invalid count, expected: 1, actual: %d", len(resp))
	}

	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to unmarshal OpenAPI document: %s", err)
	}
	got := make([]string, 0, len(doc.Paths))
	for _, item := range doc.Paths {
		for _, operation := range item {
			got = append(got, operation.OperationID)
		}
	}
	slices.Sort(got)

	want := []string{
		"GroupService_Get",
		"GroupService_Get2",
		"LookUpUser",
		"LookUpUser2",
		"UserService_Find",
		"UserService_Find2",
		"UserService_List",
		"UserService_List2",
		"UserService_LookUp",
		"UserService_LookUp2",
		"v1UserService_Get",
		"v1UserService_Get2",
		"v2UserService_Get",
		"v2UserService_Get2",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("operation IDs differ (-want +got):\n%s", diff)
	}
}

// TestGenerateMultiFileNamingConsistency tests issue #6308:
// When using simple naming strategy with multiple files, $refs and definitions
// must use consistent names. Previously, renderServices() would use one cache
// while renderMessagesAsDefinition() would use a different filtered cache,
// causing $ref mismatches.
func TestGenerateMultiFileNamingConsistency(t *testing.T) {
	t.Parallel()

	// File 1: types.proto - has a nested Status enum that could collide with google.rpc.Status
	const typesProto = `
	file_to_generate: "myapi/types.proto"
	proto_file: {
		name: "myapi/types.proto"
		package: "myapi"
		message_type: {
			name: "Operation"
			field: {
				name: "status"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_ENUM
				type_name: ".myapi.Operation.Status"
				json_name: "status"
			}
			enum_type: {
				name: "Status"
				value: { name: "UNKNOWN" number: 0 }
				value: { name: "RUNNING" number: 1 }
				value: { name: "COMPLETED" number: 2 }
			}
		}
		message_type: {
			name: "GetOperationRequest"
			field: {
				name: "name"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "name"
			}
		}
		service: {
			name: "OperationService"
			method: {
				name: "GetOperation"
				input_type: ".myapi.GetOperationRequest"
				output_type: ".myapi.Operation"
				options: {
					[google.api.http]: {
						get: "/v1/operations/{name}"
					}
				}
			}
		}
		options: {
			go_package: "github.com/myapi/v1;myapi"
		}
	}`

	// File 2: service.proto - references google.rpc.Status via default error responses
	// but does NOT use Operation.Status
	const serviceProto = `
	file_to_generate: "myapi/service.proto"
	proto_file: {
		name: "myapi/service.proto"
		package: "myapi"
		message_type: {
			name: "EchoRequest"
			field: {
				name: "message"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "message"
			}
		}
		message_type: {
			name: "EchoResponse"
			field: {
				name: "message"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "message"
			}
		}
		service: {
			name: "EchoService"
			method: {
				name: "Echo"
				input_type: ".myapi.EchoRequest"
				output_type: ".myapi.EchoResponse"
				options: {
					[google.api.http]: {
						post: "/v1/echo"
						body: "*"
					}
				}
			}
		}
		options: {
			go_package: "github.com/myapi/v1;myapi"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(typesProto), &req1); err != nil {
		t.Fatalf("failed to unmarshal types proto: %s", err)
	}
	if err := prototext.Unmarshal([]byte(serviceProto), &req2); err != nil {
		t.Fatalf("failed to unmarshal service proto: %s", err)
	}

	// Combine into single request, processing types.proto first
	req1.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req1.FileToGenerate = append(req1.FileToGenerate, req2.FileToGenerate...)

	// Use "simple" naming strategy which is most likely to produce collisions
	resp := requireGenerateWithNamingStrategy(t, &req1, genopenapi.FormatJSON, false, false, "simple")

	if len(resp) != 2 {
		t.Fatalf("expected 2 response files, got %d", len(resp))
	}

	// For each output file, verify that all $refs have matching definitions
	for _, r := range resp {
		content := r.GetContent()

		// Parse the JSON to verify $ref consistency
		var doc map[string]interface{}
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("failed to parse OpenAPI JSON for %s: %v", r.GetName(), err)
		}

		definitions, ok := doc["definitions"].(map[string]interface{})
		if !ok {
			// No definitions is acceptable for some files
			continue
		}

		// Collect all $refs from the document
		refs := collectRefs(doc)

		// Verify each $ref has a matching definition
		for ref := range refs {
			// Extract definition name from $ref (format: "#/definitions/Name")
			if !strings.HasPrefix(ref, "#/definitions/") {
				continue
			}
			defName := strings.TrimPrefix(ref, "#/definitions/")

			if _, exists := definitions[defName]; !exists {
				t.Errorf("file %s: $ref %q has no matching definition. Available definitions: %v",
					r.GetName(), ref, getKeys(definitions))
			}
		}
	}
}

// collectRefs recursively collects all $ref values from a document
func collectRefs(v interface{}) map[string]bool {
	refs := make(map[string]bool)
	collectRefsRecursive(v, refs)
	return refs
}

func collectRefsRecursive(v interface{}, refs map[string]bool) {
	switch val := v.(type) {
	case map[string]interface{}:
		if ref, ok := val["$ref"].(string); ok {
			refs[ref] = true
		}
		for _, child := range val {
			collectRefsRecursive(child, refs)
		}
	case []interface{}:
		for _, item := range val {
			collectRefsRecursive(item, refs)
		}
	}
}

func getKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestGenerateEnumInNestedMessageMultiComponentPackage tests issue #6366:
// When a service method returns a message that contains another message with an
// enum field, and the package has multiple components (e.g. "example.v1"),
// protoc-gen-openapiv2 panicked with "can't resolve OpenAPI ref from typename".
// This was caused by two bugs in PR #6315:
//  1. collectReferencedNamesForCache pre-populated all message FQMNs before scanning
//     services, causing collectNestedTypeFQNs to short-circuit on already-visited
//     entries and miss nested enum types.
//  2. The package filter compared only the first dot-component against the full
//     multi-component package name, so it never matched.
func TestGenerateEnumInNestedMessageMultiComponentPackage(t *testing.T) {
	t.Parallel()

	// Single file with multi-component package "example.v1":
	// service Do(DoRequest) returns (DoResponse)
	// DoResponse has field "what" of type What
	// What has field "type" of enum EventType
	const protoText = `
	file_to_generate: "example/v1/example.proto"
	proto_file: {
		name: "example/v1/example.proto"
		package: "example.v1"
		message_type: {
			name: "DoRequest"
		}
		message_type: {
			name: "DoResponse"
			field: {
				name: "what"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_MESSAGE
				type_name: ".example.v1.What"
				json_name: "what"
			}
		}
		message_type: {
			name: "What"
			field: {
				name: "type"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_ENUM
				type_name: ".example.v1.EventType"
				json_name: "type"
			}
		}
		enum_type: {
			name: "EventType"
			value: { name: "EVENT_TYPE_UNSPECIFIED" number: 0 }
			value: { name: "EVENT_TYPE_ONE" number: 1 }
		}
		service: {
			name: "ExampleService"
			method: {
				name: "Do"
				input_type: ".example.v1.DoRequest"
				output_type: ".example.v1.DoResponse"
				options: {
					[google.api.http]: {
						post: "/v1/do"
						body: "*"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/v1;example"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(protoText), &req); err != nil {
		t.Fatalf("failed to unmarshal proto: %s", err)
	}

	// This should not panic. Before the fix, it panicked with:
	// "can't resolve OpenAPI ref from typename .example.v1.EventType"
	resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

	if len(resp) != 1 {
		t.Fatalf("expected 1 response file, got %d", len(resp))
	}

	content := resp[0].GetContent()

	var doc map[string]interface{}
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatalf("failed to parse OpenAPI JSON: %v", err)
	}

	definitions, ok := doc["definitions"].(map[string]interface{})
	if !ok {
		t.Fatal("expected definitions in OpenAPI output")
	}

	// Verify all $refs resolve to existing definitions
	refs := collectRefs(doc)
	for ref := range refs {
		if !strings.HasPrefix(ref, "#/definitions/") {
			continue
		}
		defName := strings.TrimPrefix(ref, "#/definitions/")
		if _, exists := definitions[defName]; !exists {
			t.Errorf("$ref %q has no matching definition. Available definitions: %v",
				ref, getKeys(definitions))
		}
	}
}

// TestGenerateCrossPackageMessageReference tests a scenario related to #6366:
// When a message in the current file references a message type from a different
// proto package, the cross-package type must be included in the naming cache.
// Without this, renderMessagesAsDefinition panics because it renders all
// messages from the file but the naming cache only contains types reachable
// from service method request/response types.
func TestGenerateCrossPackageMessageReference(t *testing.T) {
	t.Parallel()

	// File 1: user.proto defines User in package domains.user.v1
	// File 2: usercontrol.proto has a service and a message referencing User
	const userProto = `
	file_to_generate: "domains/user/v1/user.proto"
	proto_file: {
		name: "domains/user/v1/user.proto"
		package: "domains.user.v1"
		message_type: {
			name: "User"
			field: {
				name: "name"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "name"
			}
		}
		options: {
			go_package: "github.com/example/domains/user/v1;user"
		}
	}`

	const usercontrolProto = `
	file_to_generate: "usercontrol/v1/usercontrol.proto"
	proto_file: {
		name: "usercontrol/v1/usercontrol.proto"
		package: "usercontrol.v1"
		dependency: "domains/user/v1/user.proto"
		message_type: {
			name: "ListUsersRequest"
		}
		message_type: {
			name: "ListUsersResponse"
			field: {
				name: "users"
				number: 1
				label: LABEL_REPEATED
				type: TYPE_MESSAGE
				type_name: ".domains.user.v1.User"
				json_name: "users"
			}
		}
		service: {
			name: "UserControlService"
			method: {
				name: "ListUsers"
				input_type: ".usercontrol.v1.ListUsersRequest"
				output_type: ".usercontrol.v1.ListUsersResponse"
				options: {
					[google.api.http]: {
						get: "/v1/users"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/usercontrol/v1;usercontrol"
		}
	}`

	var req1, req2 pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(userProto), &req1); err != nil {
		t.Fatalf("failed to unmarshal user proto: %s", err)
	}
	if err := prototext.Unmarshal([]byte(usercontrolProto), &req2); err != nil {
		t.Fatalf("failed to unmarshal usercontrol proto: %s", err)
	}

	// Combine: process both files, but only generate usercontrol
	req2.ProtoFile = append(req1.ProtoFile, req2.ProtoFile...)
	req2.FileToGenerate = []string{"usercontrol/v1/usercontrol.proto"}

	// This should not panic
	resp := requireGenerate(t, &req2, genopenapi.FormatJSON, false, false, false)

	if len(resp) != 1 {
		t.Fatalf("expected 1 response file, got %d", len(resp))
	}

	var doc map[string]interface{}
	if err := yaml.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to parse OpenAPI JSON: %v", err)
	}

	definitions, ok := doc["definitions"].(map[string]interface{})
	if !ok {
		t.Fatal("expected definitions in OpenAPI output")
	}

	refs := collectRefs(doc)
	for ref := range refs {
		if !strings.HasPrefix(ref, "#/definitions/") {
			continue
		}
		defName := strings.TrimPrefix(ref, "#/definitions/")
		if _, exists := definitions[defName]; !exists {
			t.Errorf("$ref %q has no matching definition. Available definitions: %v",
				ref, getKeys(definitions))
		}
	}
}

// TestGenerateCustomRefToOtherPackage verifies that a message in another proto
// package, referenced only through a custom `ref` in an openapiv2_operation
// option, is resolved and emitted as a definition.
func TestGenerateCustomRefToOtherPackage(t *testing.T) {
	t.Parallel()

	const commonProto = `
	file_to_generate: "common/errors.proto"
	proto_file: {
		name: "common/errors.proto"
		package: "common"
		message_type: {
			name: "ErrorDetail"
			field: {
				name: "message"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "message"
			}
		}
		options: {
			go_package: "example.com/repro/common"
		}
	}`
	const serviceProto = `
	file_to_generate: "service.proto"
	proto_file: {
		name: "service.proto"
		package: "example"
		dependency: "common/errors.proto"
		message_type: {
			name: "EchoRequest"
		}
		message_type: {
			name: "EchoResponse"
		}
		service: {
			name: "EchoService"
			method: {
				name: "Echo"
				input_type: ".example.EchoRequest"
				output_type: ".example.EchoResponse"
				options: {
					[google.api.http]: {
						get: "/v1/echo"
					}
				}
			}
		}
		options: {
			go_package: "example.com/repro/example"
		}
	}`

	var common, svc pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(commonProto), &common); err != nil {
		t.Fatalf("failed to unmarshal common proto: %s", err)
	}
	if err := prototext.Unmarshal([]byte(serviceProto), &svc); err != nil {
		t.Fatalf("failed to unmarshal service proto: %s", err)
	}

	meth := svc.ProtoFile[0].Service[0].Method[0]
	proto.SetExtension(meth.Options, openapi_options.E_Openapiv2Operation, &openapi_options.Operation{
		Responses: map[string]*openapi_options.Response{
			"400": {
				Description: "Bad request",
				Schema: &openapi_options.Schema{
					JsonSchema: &openapi_options.JSONSchema{Ref: ".common.ErrorDetail"},
				},
			},
		},
	})

	svc.ProtoFile = append(common.ProtoFile, svc.ProtoFile...)
	svc.FileToGenerate = []string{"service.proto"}

	resp := requireGenerate(t, &svc, genopenapi.FormatJSON, false, false, false)
	if len(resp) != 1 {
		t.Fatalf("expected 1 response file, got %d", len(resp))
	}

	var doc map[string]interface{}
	if err := yaml.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to parse OpenAPI JSON: %v", err)
	}
	definitions, ok := doc["definitions"].(map[string]interface{})
	if !ok {
		t.Fatal("expected definitions in OpenAPI output")
	}
	if _, ok := definitions["commonErrorDetail"]; !ok {
		t.Errorf("expected definition commonErrorDetail, got %v", getKeys(definitions))
	}
	for ref := range collectRefs(doc) {
		if !strings.HasPrefix(ref, "#/definitions/") {
			t.Errorf("unresolved $ref %q", ref)
		}
	}
}

func TestDeprecateFieldsAndMethods(t *testing.T) {
	t.Parallel()

	t.Run("deprecated file with merge disabled", func(t *testing.T) {
		t.Parallel()

		const in = `
		file_to_generate: "example/v1/deprecated.proto"
		proto_file: {
			name: "example/v1/deprecated.proto"
			package: "example.v1"
			message_type: {
				name: "Request"
				field: {
					name: "id"
					number: 1
					label: LABEL_OPTIONAL
					type: TYPE_STRING
					json_name: "id"
				}
				field: {
					name: "name"
					number: 2
					label: LABEL_OPTIONAL
					type: TYPE_STRING
					json_name: "name"
				}
			}
			message_type: {
				name: "Response"
			}
			service: {
				name: "TestService"
				method: {
					name: "TestMethod"
					input_type: ".example.v1.Request"
					output_type: ".example.v1.Response"
					options: {
						[google.api.http]: {
							post: "/v1/test/{id}"
							body: "*"
						}
					}
				}
			}
			options: {
				go_package: "example/v1;example"
				deprecated: true
			}
		}`

		var req pluginpb.CodeGeneratorRequest
		if err := prototext.Unmarshal([]byte(in), &req); err != nil {
			t.Fatalf("failed to unmarshal proto: %s", err)
		}

		resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, true)
		if len(resp) != 1 {
			t.Fatalf("expected 1 response file, got %d", len(resp))
		}

		content := resp[0].GetContent()

		// Parse the JSON to verify the structure
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("failed to parse OpenAPI JSON: %v", err)
		}

		// Check that the method is deprecated
		paths, ok := doc["paths"].(map[string]any)
		if !ok {
			t.Fatal("expected paths in OpenAPI output")
		}

		path, ok := paths["/v1/test/{id}"].(map[string]any)
		if !ok {
			t.Fatal("expected /v1/test/{id} path in OpenAPI output")
		}

		post, ok := path["post"].(map[string]any)
		if !ok {
			t.Fatal("expected POST operation in /v1/test/{id} path")
		}

		// Verify the method itself is marked as deprecated
		if deprecated, ok := post["deprecated"].(bool); !ok || !deprecated {
			t.Error("expected POST operation to be marked as deprecated")
		}

		// Verify that parameters are marked as deprecated
		parameters, ok := post["parameters"].([]any)
		if !ok {
			t.Fatal("expected parameters in POST operation")
		}

		foundDeprecatedParam := false
		for _, p := range parameters {
			param, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if deprecated, ok := param["deprecated"].(bool); ok && deprecated {
				foundDeprecatedParam = true
				break
			}
		}
		if !foundDeprecatedParam {
			t.Error("expected at least one parameter to be marked as deprecated")
		}
	})

	t.Run("deprecated file with merge enabled", func(t *testing.T) {
		t.Parallel()

		const file1 = `
		name: "example/v1/deprecated1.proto"
		package: "example.v1"
		message_type: {
			name: "Message1"
			field: {
				name: "field1"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "field1"
			}
		}
		service: {
			name: "Service1"
			method: {
				name: "Method1"
				input_type: ".example.v1.Message1"
				output_type: ".example.v1.Message1"
				options: {
					[google.api.http]: {
						get: "/v1/method1"
					}
				}
			}
		}
		options: {
			go_package: "example/v1;example"
			deprecated: true
		}`

		const file2 = `
		name: "example/v1/notdeprecated.proto"
		package: "example.v1"
		message_type: {
			name: "Message2"
			field: {
				name: "field2"
				number: 1
				label: LABEL_OPTIONAL
				type: TYPE_STRING
				json_name: "field2"
			}
		}
		service: {
			name: "Service2"
			method: {
				name: "Method2"
				input_type: ".example.v1.Message2"
				output_type: ".example.v1.Message2"
				options: {
					[google.api.http]: {
						get: "/v1/method2"
					}
				}
			}
		}
		options: {
			go_package: "example/v1;example"
		}`

		req := &pluginpb.CodeGeneratorRequest{
			FileToGenerate: []string{"example/v1/deprecated1.proto", "example/v1/notdeprecated.proto"},
			Parameter:      proto.String("allow_merge=true,merge_file_name=merged"),
		}

		var fd1, fd2 descriptorpb.FileDescriptorProto
		if err := prototext.Unmarshal([]byte(file1), &fd1); err != nil {
			t.Fatalf("failed to unmarshal proto1: %s", err)
		}
		if err := prototext.Unmarshal([]byte(file2), &fd2); err != nil {
			t.Fatalf("failed to unmarshal proto2: %s", err)
		}

		req.ProtoFile = []*descriptorpb.FileDescriptorProto{&fd1, &fd2}

		resp := requireGenerate(t, req, genopenapi.FormatJSON, false, true, true)
		if len(resp) != 1 {
			t.Fatalf("expected 1 merged response file, got %d", len(resp))
		}

		content := resp[0].GetContent()

		var doc map[string]any
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("failed to parse OpenAPI JSON: %v", err)
		}

		// Check paths for method deprecation
		paths, ok := doc["paths"].(map[string]any)
		if !ok {
			t.Fatal("expected paths in OpenAPI output")
		}

		// Method1 should be deprecated
		path1, ok := paths["/v1/method1"].(map[string]any)
		if !ok {
			t.Fatal("expected /v1/method1 path in OpenAPI output")
		}

		get1, ok := path1["get"].(map[string]any)
		if !ok {
			t.Fatal("expected GET operation in /v1/method1 path")
		}

		if deprecated, ok := get1["deprecated"].(bool); !ok || !deprecated {
			t.Error("expected Method1 to be marked as deprecated")
		}

		// Method2 should NOT be deprecated
		path2, ok := paths["/v1/method2"].(map[string]any)
		if !ok {
			t.Fatal("expected /v1/method2 path in OpenAPI output")
		}

		get2, ok := path2["get"].(map[string]any)
		if !ok {
			t.Fatal("expected GET operation in /v1/method2 path")
		}

		if deprecated, ok := get2["deprecated"].(bool); ok && deprecated {
			t.Error("expected Method2 NOT to be marked as deprecated")
		}
	})

	t.Run("non-deprecated file should not have deprecated fields", func(t *testing.T) {
		t.Parallel()

		const in = `
		file_to_generate: "example/v1/notdeprecated2.proto"
		proto_file: {
			name: "example/v1/notdeprecated2.proto"
			package: "example.v1"
			message_type: {
				name: "Message"
				field: {
					name: "field1"
					number: 1
					label: LABEL_OPTIONAL
					type: TYPE_STRING
					json_name: "field1"
				}
			}
			service: {
				name: "TestService"
				method: {
					name: "TestMethod"
					input_type: ".example.v1.Message"
					output_type: ".example.v1.Message"
					options: {
						[google.api.http]: {
							get: "/v1/test"
						}
					}
				}
			}
			options: {
				go_package: "example/v1;example"
			}
		}`

		var req pluginpb.CodeGeneratorRequest
		if err := prototext.Unmarshal([]byte(in), &req); err != nil {
			t.Fatalf("failed to unmarshal proto: %s", err)
		}

		resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, true)
		if len(resp) != 1 {
			t.Fatalf("expected 1 response file, got %d", len(resp))
		}

		content := resp[0].GetContent()

		var doc map[string]any
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			t.Fatalf("failed to parse OpenAPI JSON: %v", err)
		}

		paths, ok := doc["paths"].(map[string]any)
		if !ok {
			t.Fatal("expected paths in OpenAPI output")
		}

		path, ok := paths["/v1/test"].(map[string]any)
		if !ok {
			t.Fatal("expected /v1/test path in OpenAPI output")
		}

		get, ok := path["get"].(map[string]any)
		if !ok {
			t.Fatal("expected GET operation in /v1/test path")
		}

		if deprecated, ok := get["deprecated"].(bool); ok && deprecated {
			t.Error("expected TestMethod NOT to be marked as deprecated in non-deprecated file")
		}
	})
}

func TestGenerateServerStreamingResultSchema(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "x/a.proto"
	proto_file: {
		name: "x/a.proto"
		package: "x"
		dependency: "google/protobuf/empty.proto"
		dependency: "google/protobuf/timestamp.proto"
		message_type: {
			name: "Names"
			field: {
				name: "names"
				number: 1
				label: LABEL_REPEATED
				type: TYPE_STRING
				json_name: "names"
			}
		}
		service: {
			name: "A"
			method: {
				name: "Times"
				input_type: ".google.protobuf.Empty"
				output_type: ".google.protobuf.Timestamp"
				server_streaming: true
				options: {
					[google.api.http]: {
						get: "/times"
					}
				}
			}
			method: {
				name: "Pings"
				input_type: ".google.protobuf.Empty"
				output_type: ".google.protobuf.Empty"
				server_streaming: true
				options: {
					[google.api.http]: {
						get: "/pings"
					}
				}
			}
			method: {
				name: "ListNames"
				input_type: ".google.protobuf.Empty"
				output_type: ".x.Names"
				server_streaming: true
				options: {
					[google.api.http]: {
						get: "/names"
						response_body: "names"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/x"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal input: %s", err)
	}
	req.ProtoFile = append([]*descriptorpb.FileDescriptorProto{
		protodesc.ToFileDescriptorProto(emptypb.File_google_protobuf_empty_proto),
		protodesc.ToFileDescriptorProto(timestamppb.File_google_protobuf_timestamp_proto),
	}, req.ProtoFile...)
	resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Schema map[string]any
			}
		}
	}
	if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to parse output: %s", err)
	}

	for path, wantResult := range map[string]map[string]any{
		"/times": {"type": "string", "format": "date-time"},
		"/pings": {"type": "object", "properties": map[string]any{}},
		"/names": {"type": "array", "items": map[string]any{"type": "string"}},
	} {
		schema := doc.Paths[path]["get"].Responses["200"].Schema
		properties, _ := schema["properties"].(map[string]any)
		if diff := cmp.Diff(wantResult, properties["result"]); diff != "" {
			t.Errorf("%s: result schema mismatch (-want +got):\n%s", path, diff)
		}
		for _, key := range []string{"format", "items"} {
			if v, ok := schema[key]; ok {
				t.Errorf("%s: stream result object has %s %v, want none", path, key, v)
			}
		}
	}
}

// TestGenerateHttpBodyResponse checks that a response body that is a
// google.api.HttpBody, either the response message or the field selected by
// response_body, is described as binary: the runtime writes the data field as
// the raw response body, not as a JSON object. A repeated HttpBody field and a
// field of an HttpBody are still JSON.
func TestGenerateHttpBodyResponse(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "files.proto"
	proto_file: {
		name: "files.proto"
		package: "example"
		dependency: "google/api/httpbody.proto"
		dependency: "google/protobuf/empty.proto"
		message_type: {
			name: "Report"
			field: { name: "file" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".google.api.HttpBody" json_name: "file" options: { [google.api.field_behavior]: REQUIRED } }
			field: { name: "parts" number: 2 label: LABEL_REPEATED type: TYPE_MESSAGE type_name: ".google.api.HttpBody" json_name: "parts" }
		}
		service: {
			name: "FileService"
			method: {
				name: "GetFile"
				input_type: ".google.protobuf.Empty"
				output_type: ".google.api.HttpBody"
				options: {
					[google.api.http]: {
						get: "/file"
					}
				}
			}
			method: {
				name: "StreamFile"
				input_type: ".google.protobuf.Empty"
				output_type: ".google.api.HttpBody"
				server_streaming: true
				options: {
					[google.api.http]: {
						get: "/file:stream"
					}
				}
			}
			method: {
				name: "GetReport"
				input_type: ".google.protobuf.Empty"
				output_type: ".example.Report"
				options: {
					[google.api.http]: {
						get: "/report"
						response_body: "file"
						additional_bindings: { get: "/report/parts" response_body: "parts" }
						additional_bindings: { get: "/report/json" }
					}
				}
			}
			method: {
				name: "StreamReport"
				input_type: ".google.protobuf.Empty"
				output_type: ".example.Report"
				server_streaming: true
				options: {
					[google.api.http]: {
						get: "/report:stream"
						response_body: "file"
					}
				}
			}
			method: {
				name: "StreamContentType"
				input_type: ".google.protobuf.Empty"
				output_type: ".google.api.HttpBody"
				server_streaming: true
				options: {
					[google.api.http]: {
						get: "/type:stream"
						response_body: "content_type"
					}
				}
			}
		}
		options: {
			go_package: "github.com/example/x"
		}
	}`

	var req pluginpb.CodeGeneratorRequest
	if err := prototext.Unmarshal([]byte(in), &req); err != nil {
		t.Fatalf("failed to unmarshal input: %s", err)
	}
	req.ProtoFile = append([]*descriptorpb.FileDescriptorProto{
		protodesc.ToFileDescriptorProto(anypb.File_google_protobuf_any_proto),
		protodesc.ToFileDescriptorProto(emptypb.File_google_protobuf_empty_proto),
		protodesc.ToFileDescriptorProto(httpbody.File_google_api_httpbody_proto),
	}, req.ProtoFile...)
	resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

	var doc struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Schema map[string]any
			}
		}
	}
	if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
		t.Fatalf("failed to parse output: %s", err)
	}

	for _, path := range []string{"/file", "/file:stream", "/report", "/report:stream"} {
		schema := doc.Paths[path]["get"].Responses["200"].Schema
		if schema["type"] != "string" || schema["format"] != "binary" || schema["$ref"] != nil || schema["required"] != nil {
			t.Errorf("%s: got response schema %v, want a binary string", path, schema)
		}
		if properties, _ := schema["properties"].(map[string]any); len(properties) != 0 {
			t.Errorf("%s: got properties %v, want none", path, properties)
		}
	}
	for path, want := range map[string]map[string]any{
		"/report/parts": {"type": "array", "items": map[string]any{"type": "object", "$ref": "#/definitions/apiHttpBody"}},
		"/report/json":  {"$ref": "#/definitions/exampleReport"},
		"/type:stream": {
			"type":       "object",
			"title":      "Stream result of apiHttpBody",
			"properties": map[string]any{"result": map[string]any{"type": "string"}},
		},
	} {
		schema := doc.Paths[path]["get"].Responses["200"].Schema
		if properties, ok := schema["properties"].(map[string]any); ok {
			delete(properties, "error")
		}
		if diff := cmp.Diff(want, schema); diff != "" {
			t.Errorf("%s: response schema mismatch (-want +got):\n%s", path, diff)
		}
	}
}

func TestGenerateBodyDefinitionPerBinding(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "cloudbuild.proto"
	proto_file: {
		name: "cloudbuild.proto"
		package: "example"
		message_type: {
			name: "CancelBuildRequest"
			field: { name: "project_id" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "projectId" options: { [google.api.field_behavior]: REQUIRED } }
			field: { name: "id" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "id" options: { [google.api.field_behavior]: REQUIRED } }
			field: { name: "name" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "name" options: {
				[grpc.gateway.protoc_gen_openapiv2.options.openapiv2_field]: { extensions: { key: "x-resource" value: { string_value: "build" } } } } }
		}
		message_type: { name: "Build" }
		service: {
			name: "CloudBuild"
			method: {
				name: "CancelBuild"
				input_type: ".example.CancelBuildRequest"
				output_type: ".example.Build"
				options: { [google.api.http]: { %s } }
			}
		}
		options: { go_package: "github.com/example/x" }
	}`

	type body struct {
		Definition           string
		Properties, Required []string
	}
	const (
		byID     = `post: "/v1/projects/{project_id}/builds/{id}:cancel" body: "*"`
		byName   = `additional_bindings: { post: "/v1/{name=projects/*/builds/*}:cancel" body: "*" }`
		byIDV2   = `additional_bindings: { post: "/v2/projects/{project_id}/builds/{id}:cancel" body: "*" }`
		byNameV2 = `additional_bindings: { post: "/v2/{name=projects/*/builds/*}:cancel" body: "*" }`
		byBuild  = `additional_bindings: { post: "/v1/builds/{id}:cancel" body: "*" }`
	)
	first := body{"CloudBuildCancelBuildBody", []string{"name"}, nil}
	second := body{"CloudBuildCancelBuildBody2", []string{"id", "project_id"}, []string{"id", "project_id"}}
	third := body{"CloudBuildCancelBuildBody3", []string{"name", "project_id"}, []string{"project_id"}}

	for _, tc := range []struct {
		name     string
		bindings []string
		want     map[string]body
	}{
		{
			name:     "other path parameters",
			bindings: []string{byID, byName},
			want: map[string]body{
				"/v1/projects/{project_id}/builds/{id}:cancel": first,
				"/v1/{name}:cancel":                            second,
			},
		},
		{
			name:     "same path parameters",
			bindings: []string{byID, byIDV2},
			want: map[string]body{
				"/v1/projects/{project_id}/builds/{id}:cancel": first,
				"/v2/projects/{project_id}/builds/{id}:cancel": first,
			},
		},
		{
			name:     "three sets of path parameters",
			bindings: []string{byID, byName, byBuild},
			want: map[string]body{
				"/v1/projects/{project_id}/builds/{id}:cancel": first,
				"/v1/{name}:cancel":                            second,
				"/v1/builds/{id}:cancel":                       third,
			},
		},
		{
			name:     "sets that come back",
			bindings: []string{byID, byName, byIDV2, byNameV2},
			want: map[string]body{
				"/v1/projects/{project_id}/builds/{id}:cancel": first,
				"/v1/{name}:cancel":                            second,
				"/v2/projects/{project_id}/builds/{id}:cancel": first,
				"/v2/{name}:cancel":                            second,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal(fmt.Appendf(nil, in, strings.Join(tc.bindings, " ")), &req); err != nil {
				t.Fatalf("failed to unmarshal input: %s", err)
			}
			resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

			var doc struct {
				Paths map[string]map[string]struct {
					Parameters []struct {
						In     string
						Schema struct {
							Ref string `json:"$ref"`
						}
					}
				}
				Definitions map[string]struct {
					Properties map[string]any
					Required   []string
				}
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}

			got := map[string]body{}
			for path, item := range doc.Paths {
				for _, p := range item["post"].Parameters {
					if p.In != "body" {
						continue
					}
					name := strings.TrimPrefix(p.Schema.Ref, "#/definitions/")
					def, ok := doc.Definitions[name]
					if !ok {
						t.Fatalf("%s: %q does not resolve", path, p.Schema.Ref)
					}
					slices.Sort(def.Required)
					got[path] = body{name, slices.Sorted(maps.Keys(def.Properties)), def.Required}
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("body definitions mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestGenerateRequiredJSONNamesOmitPathParams checks that a message-level
// required list spelled with JSON names leaves out a path parameter and the
// oneof siblings of a path parameter from the request body definition. Required
// entries that name a rendered field stay.
func TestGenerateRequiredJSONNamesOmitPathParams(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "things.proto"
	proto_file: {
		name: "things.proto"
		package: "example"
		message_type: { name: "Thing" }
		%s
		service: {
			name: "Things"
			method: {
				name: "UpdateThing"
				input_type: ".example.UpdateThingRequest"
				output_type: ".example.Thing"
				options: { [google.api.http]: { %s } }
			}
		}
		options: { go_package: "github.com/example/x" }
		source_code_info: {}
		syntax: "proto3"
	}`

	oneofRequest := func(required string) string {
		return fmt.Sprintf(`
		message_type: {
			name: "UpdateThingRequest"
			field: { name: "a" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "a" oneof_index: 0 }
			field: { name: "b_value" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "bValue" oneof_index: 0 }
			field: { name: "note" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "note" }
			oneof_decl: { name: "selector" }
			options: { [grpc.gateway.protoc_gen_openapiv2.options.openapiv2_schema]: { json_schema: { required: [%q] } } }
		}`, required)
	}
	pathRequest := func(required string) string {
		return fmt.Sprintf(`
		message_type: {
			name: "UpdateThingRequest"
			field: { name: "a_value" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "aValue" }
			field: { name: "b_value" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "bValue" }
			field: { name: "note" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "note" }
			options: { [grpc.gateway.protoc_gen_openapiv2.options.openapiv2_schema]: { json_schema: { required: [%q] } } }
		}`, required)
	}
	const collisionRequest = `
		message_type: {
			name: "UpdateThingRequest"
			field: { name: "a" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "a" oneof_index: 0 }
			field: { name: "b_value" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "note" oneof_index: 0 }
			field: { name: "note" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "noteText" }
			oneof_decl: { name: "selector" }
			options: { [grpc.gateway.protoc_gen_openapiv2.options.openapiv2_schema]: { json_schema: { required: ["note"] } } }
		}`
	const emptyObjectRequest = `
		message_type: {
			name: "EntityId"
			field: { name: "value" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "value" }
		}
		message_type: {
			name: "UpdateThingRequest"
			field: { name: "entity_id" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.EntityId" json_name: "entityId" }
			field: { name: "note" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "note" }
			options: { [grpc.gateway.protoc_gen_openapiv2.options.openapiv2_schema]: { json_schema: { required: ["entityId"] } } }
		}`

	type body struct {
		Definition           string
		Properties, Required []string
	}
	for _, tc := range []struct {
		name     string
		messages string
		binding  string
		want     body
	}{
		{
			name:     "oneof sibling required by JSON name",
			messages: oneofRequest("bValue"),
			binding:  `post: "/v1/things/{a}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"note"}, nil},
		},
		{
			name:     "oneof sibling required by proto name",
			messages: oneofRequest("b_value"),
			binding:  `post: "/v1/things/{a}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"note"}, nil},
		},
		{
			name:     "path parameter field required by JSON name",
			messages: pathRequest("aValue"),
			binding:  `post: "/v1/things/{a_value}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"bValue", "note"}, nil},
		},
		{
			name:     "path parameter field required by proto name",
			messages: pathRequest("a_value"),
			binding:  `post: "/v1/things/{a_value}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"bValue", "note"}, nil},
		},
		{
			name:     "rendered field required by JSON name",
			messages: pathRequest("bValue"),
			binding:  `post: "/v1/things/{a_value}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"bValue", "note"}, []string{"bValue"}},
		},
		{
			name:     "rendered field proto name equals oneof sibling JSON name",
			messages: collisionRequest,
			binding:  `post: "/v1/things/{a}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"noteText"}, []string{"noteText"}},
		},
		{
			name:     "omitted empty object required by JSON name",
			messages: emptyObjectRequest,
			binding:  `post: "/v1/things/{entity_id.value}" body: "*"`,
			want:     body{"ThingsUpdateThingBody", []string{"note"}, nil},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal(fmt.Appendf(nil, in, tc.messages, tc.binding), &req); err != nil {
				t.Fatalf("failed to unmarshal input: %s", err)
			}
			reg := descriptor.NewRegistry()
			reg.SetUseJSONNamesForFields(true)
			if err := reg.Load(&req); err != nil {
				t.Fatalf("failed to load request: %s", err)
			}
			var targets []*descriptor.File
			for _, target := range req.FileToGenerate {
				f, err := reg.LookupFile(target)
				if err != nil {
					t.Fatalf("failed to lookup file: %s", err)
				}
				targets = append(targets, f)
			}
			resp, err := genopenapi.New(reg, genopenapi.FormatJSON).Generate(targets)
			if err != nil {
				t.Fatalf("failed to generate targets: %s", err)
			}

			var doc struct {
				Paths map[string]map[string]struct {
					Parameters []struct {
						In     string
						Schema struct {
							Ref string `json:"$ref"`
						}
					}
				}
				Definitions map[string]struct {
					Properties map[string]any
					Required   []string
				}
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}

			var got *body
			for path, item := range doc.Paths {
				for _, p := range item["post"].Parameters {
					if p.In != "body" {
						continue
					}
					name := strings.TrimPrefix(p.Schema.Ref, "#/definitions/")
					def, ok := doc.Definitions[name]
					if !ok {
						t.Fatalf("%s: %q does not resolve", path, p.Schema.Ref)
					}
					slices.Sort(def.Required)
					got = &body{name, slices.Sorted(maps.Keys(def.Properties)), def.Required}
				}
			}
			if got == nil {
				t.Fatal("no body parameter generated")
			}
			if diff := cmp.Diff(&tc.want, got); diff != "" {
				t.Errorf("body definition mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestGenerateNestedBodyFieldQueryParameters checks that a nested body field
// takes only itself and the other members of its oneofs out of the query
// parameters, not the remaining fields of the messages on its path.
func TestGenerateNestedBodyFieldQueryParameters(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "library.proto"
	proto_file: {
		name: "library.proto"
		package: "example"
		message_type: {
			name: "Author"
			field: { name: "name" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "name" }
			field: { name: "bio" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "bio" }
		}
		message_type: {
			name: "Book"
			field: { name: "title" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "title" }
			field: { name: "author" number: 2 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Author" json_name: "author" }
			field: { name: "text" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING oneof_index: 0 json_name: "text" }
			field: { name: "url" number: 4 label: LABEL_OPTIONAL type: TYPE_STRING oneof_index: 0 json_name: "url" }
			field: { name: "limit" number: 5 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".google.protobuf.Int32Value" json_name: "limit" }
			oneof_decl: { name: "content" }
		}
		message_type: {
			name: "CreateBookRequest"
			field: { name: "book" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Book" oneof_index: 0 json_name: "book" }
			field: { name: "isbn" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING oneof_index: 0 json_name: "isbn" }
			field: { name: "editor" number: 3 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Author" json_name: "editor" }
			oneof_decl: { name: "source" }
		}
		message_type: {
			name: "Shelf"
			field: { name: "name" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "name" }
			field: { name: "theme" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "theme" }
			field: { name: "parent" number: 3 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Shelf" json_name: "parent" }
		}
		message_type: {
			name: "CreateShelfRequest"
			field: { name: "shelf" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Shelf" json_name: "shelf" }
		}
		service: {
			name: "Library"
			method: {
				name: "Create"
				input_type: ".example.%s"
				output_type: ".example.Book"
				options: { [google.api.http]: { %s } }
			}
		}
		dependency: "google/protobuf/wrappers.proto"
		options: { go_package: "github.com/example/library" }
		source_code_info: {}
	}`

	for _, tc := range []struct {
		name  string
		input string
		rule  string
		want  []string
	}{
		{
			name:  "nested field and path parameter",
			input: "CreateBookRequest",
			rule:  `post: "/v1/books/{book.title}" body: "book.author"`,
			want: []string{
				"path:book.title", "body:book.author",
				"query:book.text", "query:book.url", "query:book.limit",
				"query:editor.name", "query:editor.bio",
			},
		},
		{
			name:  "nested oneof member",
			input: "CreateBookRequest",
			rule:  `post: "/v1/books" body: "book.text"`,
			want: []string{
				"body:book.text",
				"query:book.title", "query:book.author.name", "query:book.author.bio", "query:book.limit",
				"query:editor.name", "query:editor.bio",
			},
		},
		{
			name:  "field of a type used twice",
			input: "CreateBookRequest",
			rule:  `post: "/v1/books" body: "book.author.name"`,
			want: []string{
				"body:book.author.name",
				"query:book.title", "query:book.author.bio", "query:book.text", "query:book.url", "query:book.limit",
				"query:editor.name", "query:editor.bio",
			},
		},
		{
			name:  "field of a well-known type",
			input: "CreateBookRequest",
			rule:  `post: "/v1/books" body: "book.limit.value"`,
			want: []string{
				"body:book.limit.value",
				"query:book.title", "query:book.author.name", "query:book.author.bio", "query:book.text", "query:book.url",
				"query:editor.name", "query:editor.bio",
			},
		},
		{
			name:  "field of a recursive message",
			input: "CreateShelfRequest",
			rule:  `post: "/v1/shelves" body: "shelf.name"`,
			want:  []string{"body:shelf.name", "query:shelf.theme"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal(fmt.Appendf(nil, in, tc.input, tc.rule), &req); err != nil {
				t.Fatalf("failed to unmarshal input: %s", err)
			}
			req.ProtoFile = append([]*descriptorpb.FileDescriptorProto{
				protodesc.ToFileDescriptorProto(wrapperspb.File_google_protobuf_wrappers_proto),
			}, req.ProtoFile...)
			resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

			var doc struct {
				Paths map[string]map[string]struct {
					Parameters []struct{ Name, In string }
				}
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}

			var got []string
			for _, item := range doc.Paths {
				for _, p := range item["post"].Parameters {
					got = append(got, p.In+":"+p.Name)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("parameters mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// The path parameters that expand_slashed_path_patterns adds have no field in
// the proto file. With use_proto3_field_semantics they must work all the same.
func TestGenerateExpandedPathWithProto3FieldSemantics(t *testing.T) {
	t.Parallel()

	const in = `
	file_to_generate: "library.proto"
	proto_file: {
		name: "library.proto"
		package: "example"
		message_type: {
			name: "Book"
			field: { name: "name" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "name" }
		}
		service: {
			name: "Library"
			method: {
				name: "GetBook"
				input_type: ".example.Book"
				output_type: ".example.Book"
				options: { [google.api.http]: { get: "/v1/{name=book_shelves/*/books/*}" } }
			}
		}
		options: { go_package: "github.com/example/library" }
		source_code_info: {}
	}`

	for _, tc := range []struct {
		name      string
		jsonNames bool
		want      map[string][]string
	}{
		{
			name:      "JSON names",
			jsonNames: true,
			want: map[string][]string{
				"/v1/book_shelves/{bookShelve}/books/{book}": {"path:bookShelve", "path:book"},
			},
		},
		{
			name:      "proto names",
			jsonNames: false,
			want: map[string][]string{
				"/v1/book_shelves/{book_shelve}/books/{book}": {"path:book_shelve", "path:book"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal([]byte(in), &req); err != nil {
				t.Fatalf("failed to unmarshal input: %s", err)
			}
			reg := descriptor.NewRegistry()
			reg.SetUseJSONNamesForFields(tc.jsonNames)
			reg.SetExpandSlashedPathPatterns(true)
			reg.SetUseProto3FieldSemantics(true)
			if err := reg.Load(&req); err != nil {
				t.Fatalf("failed to load request: %s", err)
			}
			file, err := reg.LookupFile("library.proto")
			if err != nil {
				t.Fatalf("failed to lookup file: %s", err)
			}
			resp, err := genopenapi.New(reg, genopenapi.FormatJSON).Generate([]*descriptor.File{file})
			if err != nil {
				t.Fatalf("failed to generate: %s", err)
			}

			var doc struct {
				Paths map[string]map[string]struct {
					Parameters []struct{ Name, In string }
				}
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}
			got := map[string][]string{}
			for path, item := range doc.Paths {
				for _, p := range item["get"].Parameters {
					got[path] = append(got[path], p.In+":"+p.Name)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("parameters mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// A field and a field of its message can have the same name. If only one of them is
// required, the other one must not be listed as required in the rendered body.
func TestGenerateRequiredNestedFieldWithSameName(t *testing.T) {
	t.Parallel()

	const required = `options: { [google.api.field_behavior]: REQUIRED }`
	const in = `
	file_to_generate: "phones.proto"
	proto_file: {
		name: "phones.proto"
		package: "example"
		message_type: {
			name: "Phone"
			field: { name: "name" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "name" }
			field: { name: "phone" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "phone" %s }
			field: { name: "label" number: 3 label: LABEL_OPTIONAL type: TYPE_STRING json_name: "label" options: { [google.api.field_behavior]: REQUIRED } }
		}
		message_type: {
			name: "UpdatePhoneRequest"
			field: { name: "phone" number: 1 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".example.Phone" json_name: "phone" %s }
		}
		service: {
			name: "Phones"
			method: {
				name: "UpdatePhone"
				input_type: ".example.UpdatePhoneRequest"
				output_type: ".example.Phone"
				options: { [google.api.http]: { post: "/v1/{phone.name=phones/*}" body: %q } }
			}
		}
		options: { go_package: "github.com/example/x" }
		syntax: "proto3"
	}`

	for _, tc := range []struct {
		name         string
		inner, outer string
		body         string
		// The required names of the request, for body "*", and of the phone.
		wantRequest, wantPhone []string
	}{
		{
			name:      "request field is required, body is the field",
			outer:     required,
			body:      "phone",
			wantPhone: []string{"label"},
		},
		{
			name:      "nested field is required, body is the field",
			inner:     required,
			body:      "phone",
			wantPhone: []string{"label", "phone"},
		},
		{
			name:        "request field is required, body is the request",
			outer:       required,
			body:        "*",
			wantRequest: []string{"phone"},
			wantPhone:   []string{"label"},
		},
		{
			name:      "nested field is required, body is the request",
			inner:     required,
			body:      "*",
			wantPhone: []string{"label", "phone"},
		},
		{
			name:        "both are required, body is the request",
			inner:       required,
			outer:       required,
			body:        "*",
			wantRequest: []string{"phone"},
			wantPhone:   []string{"label", "phone"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var req pluginpb.CodeGeneratorRequest
			if err := prototext.Unmarshal([]byte(fmt.Sprintf(in, tc.inner, tc.outer, tc.body)), &req); err != nil {
				t.Fatalf("failed to unmarshal request: %s", err)
			}
			resp := requireGenerate(t, &req, genopenapi.FormatJSON, false, false, false)

			type schema struct {
				Required   []string
				Properties map[string]struct{ Required []string }
			}
			var doc struct {
				Paths map[string]map[string]struct {
					Parameters []struct {
						In     string
						Schema schema
					}
				}
				Definitions map[string]schema
			}
			if err := json.Unmarshal([]byte(resp[0].GetContent()), &doc); err != nil {
				t.Fatalf("failed to parse output: %s", err)
			}

			var gotRequest, gotPhone []string
			if tc.body == "*" {
				request := doc.Definitions["PhonesUpdatePhoneBody"]
				gotRequest = request.Required
				gotPhone = request.Properties["phone"].Required
			} else {
				for _, p := range doc.Paths["/v1/{phone.name}"]["post"].Parameters {
					if p.In == "body" {
						gotPhone = p.Schema.Required
					}
				}
			}
			slices.Sort(gotPhone)
			if diff := cmp.Diff(tc.wantRequest, gotRequest); diff != "" {
				t.Errorf("required fields of the request mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantPhone, gotPhone); diff != "" {
				t.Errorf("required fields of the phone mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
