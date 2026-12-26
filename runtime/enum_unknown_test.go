package runtime

import (
	"net/url"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Proto3 open enums must accept and preserve numeric values unknown to the
// local descriptor, mirroring protojson; proto2 closed enums must reject them.
func TestUnknownEnumNumbers(t *testing.T) {
	filter := utilities.NewDoubleArray(nil)

	var open examplepb.ABitOfEverything
	if err := PopulateQueryParameters(&open, url.Values{"enum_value": {"99"}}, filter); err != nil {
		t.Fatalf("open enum rejected unknown number: %v", err)
	}
	if got := int32(open.EnumValue); got != 99 {
		t.Fatalf("open enum got %d, want 99", got)
	}

	var openRep examplepb.ABitOfEverything
	if err := PopulateQueryParameters(&openRep, url.Values{"repeated_enum_value": {"99", "1"}}, filter); err != nil {
		t.Fatalf("open repeated enum rejected unknown number: %v", err)
	}
	if len(openRep.RepeatedEnumValue) != 2 || int32(openRep.RepeatedEnumValue[0]) != 99 || int32(openRep.RepeatedEnumValue[1]) != 1 {
		t.Fatalf("open repeated enum got %v", openRep.RepeatedEnumValue)
	}

	var bad examplepb.ABitOfEverything
	if err := PopulateQueryParameters(&bad, url.Values{"enum_value": {"NOT_A_NAME"}}, filter); err == nil {
		t.Fatal("unknown enum name accepted")
	}

	var closed descriptorpb.FieldDescriptorProto
	if err := PopulateQueryParameters(&closed, url.Values{"type": {"99"}}, filter); err == nil {
		t.Fatal("closed enum accepted unknown number")
	}
	if err := PopulateQueryParameters(&closed, url.Values{"type": {"1"}}, filter); err != nil {
		t.Fatalf("closed enum rejected known number: %v", err)
	}
	if closed.GetType() != descriptorpb.FieldDescriptorProto_TYPE_DOUBLE {
		t.Fatalf("closed enum got %v", closed.Type)
	}
}

// A dynamic message can have a complete enum descriptor without registering
// the enum in the process-wide registry.
func TestQueryEnumFromFieldDescriptor(t *testing.T) {
	var file descriptorpb.FileDescriptorProto
	if err := prototext.Unmarshal([]byte(`
		name: "query_enum.proto"
		package: "queryenum"
		syntax: "proto2"
		dependency: "google/protobuf/descriptor.proto"
		enum_type {
			name: "State"
			value { name: "UNKNOWN" number: 0 }
			value { name: "READY" number: 1 }
		}
		message_type {
			name: "Request"
			field { name: "state" number: 1 label: LABEL_OPTIONAL type: TYPE_ENUM type_name: ".queryenum.State" }
			field { name: "kind" number: 2 label: LABEL_OPTIONAL type: TYPE_ENUM type_name: ".google.protobuf.FieldDescriptorProto.Type" }
		}
	`), &file); err != nil {
		t.Fatal(err)
	}
	// Leave the imported enum unresolved so it still needs the global registry.
	fd, err := (protodesc.FileOptions{AllowUnresolvable: true}).New(&file, nil)
	if err != nil {
		t.Fatal(err)
	}
	md := fd.Messages().ByName("Request")
	for _, tc := range []struct{ key, value string }{
		{"state", "READY"},
		{"state", "1"},
		{"kind", "TYPE_DOUBLE"},
	} {
		msg := dynamicpb.NewMessage(md)
		if err := PopulateQueryParameters(msg, url.Values{tc.key: {tc.value}}, utilities.NewDoubleArray(nil)); err != nil {
			t.Errorf("%s=%s: %v", tc.key, tc.value, err)
			continue
		}
		if got := msg.Get(md.Fields().ByJSONName(tc.key)).Enum(); got != 1 {
			t.Errorf("%s=%s: got %d, want 1", tc.key, tc.value, got)
		}
	}
}
