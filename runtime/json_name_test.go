package runtime

import (
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/grpc-ecosystem/grpc-gateway/v2/utilities"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// newRenamedMessage returns an empty message of the type Renamed, in which
// some names are the proto name of one field and the JSON name of another:
//
//	message Renamed {
//	  string owner = 1 [json_name = "legacyOwner"];
//	  string owner_id = 2 [json_name = "owner"];
//	  Renamed team = 3 [json_name = "legacyTeam"];
//	  string team_id = 4 [json_name = "team"];
//	  Renamed crew = 5 [json_name = "legacyCrew"];
//	  Empty crew_info = 6 [json_name = "crew"];
//	  Renamed child = 7;
//	}
//	message Empty {}
func newRenamedMessage(t *testing.T) *dynamicpb.Message {
	t.Helper()
	var file descriptorpb.FileDescriptorProto
	if err := prototext.Unmarshal([]byte(`
		name: "json_name_test.proto"
		package: "jsonname"
		syntax: "proto3"
		message_type {
			name: "Renamed"
			field { name: "owner" json_name: "legacyOwner" number: 1 label: LABEL_OPTIONAL type: TYPE_STRING }
			field { name: "owner_id" json_name: "owner" number: 2 label: LABEL_OPTIONAL type: TYPE_STRING }
			field { name: "team" json_name: "legacyTeam" number: 3 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".jsonname.Renamed" }
			field { name: "team_id" json_name: "team" number: 4 label: LABEL_OPTIONAL type: TYPE_STRING }
			field { name: "crew" json_name: "legacyCrew" number: 5 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".jsonname.Renamed" }
			field { name: "crew_info" json_name: "crew" number: 6 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".jsonname.Empty" }
			field { name: "child" json_name: "child" number: 7 label: LABEL_OPTIONAL type: TYPE_MESSAGE type_name: ".jsonname.Renamed" }
		}
		message_type { name: "Empty" }
	`), &file); err != nil {
		t.Fatalf("prototext.Unmarshal() failed: %v", err)
	}
	fd, err := protodesc.NewFile(&file, nil)
	if err != nil {
		t.Fatalf("protodesc.NewFile() failed: %v", err)
	}
	return dynamicpb.NewMessage(fd.Messages().ByName("Renamed"))
}

// A name that is the JSON name of one field and the proto name of another must
// select the same field in a query parameter and in a field mask as protojson
// selects in the body: the one with that JSON name.
func TestJSONNameTakesPrecedenceOverProtoName(t *testing.T) {
	for _, tt := range []struct {
		name string
		key  string // as a query parameter
		body string
		path string // in the field mask
	}{
		{name: "JSON name that is also a proto name", key: "owner", body: `{"owner":"x"}`, path: "owner_id"},
		{name: "JSON name only", key: "legacyOwner", body: `{"legacyOwner":"x"}`, path: "owner"},
		{name: "proto name only", key: "owner_id", body: `{"owner_id":"x"}`, path: "owner_id"},
		{name: "nested", key: "child.owner", body: `{"child":{"owner":"x"}}`, path: "child.owner_id"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			want := newRenamedMessage(t)
			if err := protojson.Unmarshal([]byte(tt.body), want); err != nil {
				t.Fatalf("protojson.Unmarshal(%s) failed: %v", tt.body, err)
			}

			got := want.New().Interface()
			if err := PopulateQueryParameters(got, url.Values{tt.key: {"x"}}, utilities.NewDoubleArray(nil)); err != nil {
				t.Fatalf("PopulateQueryParameters(%q) failed: %v", tt.key, err)
			}
			if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
				t.Errorf("query parameter %q and body %s differ (-body +query):\n%s", tt.key, tt.body, diff)
			}

			fm, err := FieldMaskFromRequestBody(strings.NewReader(tt.body), want.New().Interface())
			if err != nil {
				t.Fatalf("FieldMaskFromRequestBody(%s) failed: %v", tt.body, err)
			}
			if diff := cmp.Diff([]string{tt.path}, fm.GetPaths()); diff != "" {
				t.Errorf("FieldMaskFromRequestBody(%s) paths differ (-want +got):\n%s", tt.body, diff)
			}
		})
	}
}

// Path parameters are bound by proto name, and a query parameter must not
// overwrite them or be dropped because it shares their proto name.
func TestJSONNameSharedWithPathParameter(t *testing.T) {
	msg := newRenamedMessage(t)
	if err := PopulateFieldFromPath(msg, "owner", "from path"); err != nil {
		t.Fatalf("PopulateFieldFromPath() failed: %v", err)
	}
	filter := utilities.NewDoubleArray([][]string{{"owner"}})
	values := url.Values{"owner": {"from query"}, "legacyOwner": {"ignored"}}
	if err := PopulateQueryParameters(msg, values, filter); err != nil {
		t.Fatalf("PopulateQueryParameters() failed: %v", err)
	}

	fields := msg.Descriptor().Fields()
	for name, want := range map[protoreflect.Name]string{"owner": "from path", "owner_id": "from query"} {
		if got := msg.Get(fields.ByName(name)).String(); got != want {
			t.Errorf("field %q = %q, want %q", name, got, want)
		}
	}
}

// A query key that cannot be followed to its end by JSON name must not be
// followed by proto name instead: that field may be bound from the path.
func TestJSONNameUnresolvedKeepsPathParameter(t *testing.T) {
	for _, tt := range []struct {
		name, bound, key string
		wantErr          bool
	}{
		{name: "JSON name of a scalar", bound: "team.owner", key: "team.legacyOwner", wantErr: true},
		{name: "JSON name of a message without the field", bound: "crew.owner", key: "crew.legacyOwner"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg := newRenamedMessage(t)
			if err := PopulateFieldFromPath(msg, tt.bound, "from path"); err != nil {
				t.Fatalf("PopulateFieldFromPath() failed: %v", err)
			}
			filter := utilities.NewDoubleArray([][]string{strings.Split(tt.bound, ".")})
			err := PopulateQueryParameters(msg, url.Values{tt.key: {"from query"}}, filter)
			if gotErr := err != nil; gotErr != tt.wantErr {
				t.Errorf("PopulateQueryParameters(%q) error = %v, want error: %v", tt.key, err, tt.wantErr)
			}

			parent, name, _ := strings.Cut(tt.bound, ".")
			bound := msg.Get(msg.Descriptor().Fields().ByName(protoreflect.Name(parent))).Message()
			if got := bound.Get(bound.Descriptor().Fields().ByName(protoreflect.Name(name))).String(); got != "from path" {
				t.Errorf("field %q = %q, want %q", tt.bound, got, "from path")
			}
		})
	}
}
