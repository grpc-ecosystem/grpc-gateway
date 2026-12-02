package runtime

import (
	"net/url"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime/internal/examplepb"
	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/protobuf/types/descriptorpb"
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
