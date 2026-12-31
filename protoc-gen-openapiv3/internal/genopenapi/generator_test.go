package genopenapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/pluginpb"
)

// TestGenerate_Library exercises a richer shape: query parameters, repeated
// fields, an enum, and a referenced message in the response. We don't golden
// the whole document — we just assert structural facts that lock down the
// behaviors we care about, so the test stays useful as the generator grows.
func TestGenerate_Library(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/library.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// 1. The list endpoint exists and has the expected shape.
	paths, _ := doc["paths"].(map[string]any)
	listOp, ok := paths["/v1/books"].(map[string]any)
	if !ok {
		t.Fatalf("expected /v1/books path, got: %v", paths)
	}
	get, _ := listOp["get"].(map[string]any)
	if get == nil {
		t.Fatalf("expected GET operation under /v1/books")
	}

	// 2. Query parameters are emitted for the request fields, with nested
	//    message fields flattened to dotted names. The fixture's
	//    ListBooksRequest carries:
	//      - scalar `pageSize`, `pageToken`
	//      - nested `filter` (BookFilter) → flattens to `filter.kind`,
	//        `filter.minPages`, and recursively `filter.range.start`/`.end`
	//      - WKT `updatedAfter` (Timestamp) → emitted inline as a single
	//        string parameter, NOT flattened into seconds/nanos
	//      - repeated scalar `tags` → emitted as a single array-typed param
	params, _ := get["parameters"].([]any)
	gotParams := map[string]map[string]any{}
	for _, p := range params {
		m, _ := p.(map[string]any)
		if m["in"] != "query" {
			t.Errorf("parameter %v: want in=query, got %v", m["name"], m["in"])
		}
		if name, ok := m["name"].(string); ok {
			gotParams[name] = m
		}
	}
	for _, name := range []string{
		"pageSize", "pageToken",
		"filter.kind", "filter.minPages",
		"filter.range.start", "filter.range.end",
		"filter.labels[string]",
		"updatedAfter", "tags",
	} {
		if _, ok := gotParams[name]; !ok {
			t.Errorf("missing query parameter %q", name)
		}
	}
	// `filter` itself must NOT appear as its own parameter — it has been
	// flattened away. Same for `filter.range`.
	for _, name := range []string{"filter", "filter.range"} {
		if _, ok := gotParams[name]; ok {
			t.Errorf("nested message %q should be flattened, not emitted as a parameter", name)
		}
	}
	// Fields marked google.api.field_behavior = REQUIRED become required
	// query parameters. Unannotated fields must omit the flag entirely
	// rather than emit required: false.
	if required, _ := gotParams["pageSize"]["required"].(bool); !required {
		t.Errorf("pageSize[required]: wanted true, got %v", required)
	}
	if _, ok := gotParams["pageToken"]["required"]; ok {
		t.Errorf("pageToken[required]: must not carry a required flag")
	}
	// Map-parameters are built by a separate code path.
	if required, _ := gotParams["filter.labels[string]"]["required"].(bool); !required {
		t.Errorf("filter.labels[string][required]: wanted true, got %v", required)
	}
	// Spot-check the flattened parameter shapes:
	//   filter.kind reuses the Book.Kind enum schema via $ref.
	if schema, _ := gotParams["filter.kind"]["schema"].(map[string]any); schema["$ref"] != "#/components/schemas/lib.v1.Book.Kind" {
		t.Errorf("filter.kind: want schema $ref to Book.Kind, got %v", schema)
	}
	//   updatedAfter is the WKT inline form (string/date-time), not a $ref
	//   into Timestamp's component, and not exploded into seconds/nanos.
	if schema, _ := gotParams["updatedAfter"]["schema"].(map[string]any); schema["type"] != "string" || schema["format"] != "date-time" {
		t.Errorf("updatedAfter: want inline string/date-time WKT schema, got %v", schema)
	}
	//   tags is a repeated scalar — single param with array schema.
	if schema, _ := gotParams["tags"]["schema"].(map[string]any); schema["type"] != "array" {
		t.Errorf("tags: want array schema, got %v", schema)
	}
	//   filter.labels is a map<string,string> — emitted as a single
	//   `filter.labels[string]` parameter whose schema is the value type.
	//   The `[string]` token documents the expected key type; the runtime
	//   accepts any real key value between the brackets.
	if schema, _ := gotParams["filter.labels[string]"]["schema"].(map[string]any); schema["type"] != "string" {
		t.Errorf("filter.labels[string]: want value schema type=string, got %v", schema)
	}

	// 3. The Book and ListBooksResponse schemas are emitted as components.
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	for _, name := range []string{"lib.v1.Book", "lib.v1.ListBooksResponse", "lib.v1.Book.Kind", "google.rpc.Status"} {
		if _, ok := schemas[name]; !ok {
			t.Errorf("missing component schema %q", name)
		}
	}

	// 4. The enum schema is a string with the right values. Dual-encoding
	// (also accepting integer numbers) is intentionally not represented
	// here — see ensureEnumSchema for why.
	kind, _ := schemas["lib.v1.Book.Kind"].(map[string]any)
	if kind["type"] != "string" {
		t.Errorf("Book.Kind: want type=string, got %v", kind["type"])
	}
	enumVals, _ := kind["enum"].([]any)
	if len(enumVals) != 3 {
		t.Errorf("Book.Kind: want 3 enum values, got %v", enumVals)
	}

	// 5. The Book.tags field is an array of strings (repeated scalar).
	book, _ := schemas["lib.v1.Book"].(map[string]any)
	props, _ := book["properties"].(map[string]any)
	tags, _ := props["tags"].(map[string]any)
	if tags["type"] != "array" {
		t.Errorf("Book.tags: want type=array, got %v", tags["type"])
	}
	items, _ := tags["items"].(map[string]any)
	if items["type"] != "string" {
		t.Errorf("Book.tags.items: want type=string, got %v", items["type"])
	}

	// 6. The Book.kind field is a $ref to the enum component.
	kindProp, _ := props["kind"].(map[string]any)
	if kindProp["$ref"] != "#/components/schemas/lib.v1.Book.Kind" {
		t.Errorf("Book.kind: want $ref to enum, got %v", kindProp)
	}

	// 7. The ListBooksResponse.books field is a $ref-bearing array.
	listResp, _ := schemas["lib.v1.ListBooksResponse"].(map[string]any)
	listProps, _ := listResp["properties"].(map[string]any)
	books, _ := listProps["books"].(map[string]any)
	if books["type"] != "array" {
		t.Errorf("ListBooksResponse.books: want type=array, got %v", books["type"])
	}
	bookItems, _ := books["items"].(map[string]any)
	if bookItems["$ref"] != "#/components/schemas/lib.v1.Book" {
		t.Errorf("ListBooksResponse.books.items: want $ref to Book, got %v", bookItems)
	}

	// 8. Book.published_at is a WKT Timestamp — inlined as string+date-time,
	// not a $ref. This is the property the WKT fast-path guards.
	published, _ := props["publishedAt"].(map[string]any)
	if published["type"] != "string" || published["format"] != "date-time" {
		t.Errorf("Book.publishedAt: want inline string/date-time, got %v", published)
	}

	// 9. Book.sequel is a self-reference. The cycle guard in
	// ensureMessageSchema should emit a $ref to Book without recursing.
	sequel, _ := props["sequel"].(map[string]any)
	if sequel["$ref"] != "#/components/schemas/lib.v1.Book" {
		t.Errorf("Book.sequel: want $ref to Book, got %v", sequel)
	}

	// 10. CreateBook has body="*" AND a {shelf} path param. The synthesized
	// body schema must include `book` but NOT `shelf` — this is the exact
	// case the v2 generator and earlier v3 PR get wrong.
	createOp, _ := paths["/v1/shelves/{shelf}/books"].(map[string]any)
	if createOp == nil {
		t.Fatalf("expected /v1/shelves/{shelf}/books path")
	}
	createPost, _ := createOp["post"].(map[string]any)
	body, _ := createPost["requestBody"].(map[string]any)
	content, _ := body["content"].(map[string]any)
	appJSON, _ := content["application/json"].(map[string]any)
	bodySchema, _ := appJSON["schema"].(map[string]any)
	bodyProps, _ := bodySchema["properties"].(map[string]any)
	if _, ok := bodyProps["book"]; !ok {
		t.Errorf("CreateBook body: missing 'book' property, got %v", bodyProps)
	}
	if _, ok := bodyProps["shelf"]; ok {
		t.Errorf("CreateBook body: 'shelf' must be excluded (it's a path param), got %v", bodyProps)
	}
	// And the path parameter must still be emitted as a path param.
	createParams, _ := createPost["parameters"].([]any)
	sawShelf := false
	for _, p := range createParams {
		m, _ := p.(map[string]any)
		if m["name"] == "shelf" && m["in"] == "path" {
			sawShelf = true
		}
	}
	if !sawShelf {
		t.Errorf("CreateBook: missing 'shelf' path parameter, got %v", createParams)
	}

	// 11. DeleteBook returns google.protobuf.Empty. The grpc-gateway runtime
	// writes `{}` with a 200 regardless of the response type, so the spec
	// emits a 200 with an empty object schema (via the WKT fast-path).
	// DeleteBook is also marked `deprecated = true` on the method itself,
	// which must surface as deprecated: true on the operation.
	deleteOp, _ := paths["/v1/books/{id}"].(map[string]any)
	if deleteOp == nil {
		t.Fatalf("expected /v1/books/{id} path")
	}
	deleteMethod, _ := deleteOp["delete"].(map[string]any)
	deleteResponses, _ := deleteMethod["responses"].(map[string]any)
	if _, ok := deleteResponses["200"]; !ok {
		t.Errorf("DeleteBook: want 200 response, got %v", deleteResponses)
	}
	if _, ok := deleteResponses["204"]; ok {
		t.Errorf("DeleteBook: spec must not promise 204 — runtime writes 200, got %v", deleteResponses["204"])
	}
	if got, _ := deleteMethod["deprecated"].(bool); !got {
		t.Errorf("DeleteBook: method-level deprecated must surface as deprecated:true on the operation, got %v", deleteMethod["deprecated"])
	}

	// 12. Book has two oneof groups (`format` and `provenance`). All four
	// oneof fields must appear in `properties`, and the message must carry
	// an allOf with one oneOf per group. Each oneof has a {none} guard plus
	// one per-field option that embeds the variant's actual property schema.
	for _, name := range []string{"paperbackIsbn", "ebookUrl", "boughtAt", "borrowedFrom"} {
		if _, ok := props[name]; !ok {
			t.Errorf("Book.%s: missing from properties", name)
		}
	}
	allOf, _ := book["allOf"].([]any)
	if len(allOf) != 2 {
		t.Fatalf("Book: want allOf with 2 oneOf groups, got %v", book["allOf"])
	}
	wantGroups := []map[string]bool{
		{"paperbackIsbn": true, "ebookUrl": true},
		{"boughtAt": true, "borrowedFrom": true},
	}
	for i, entry := range allOf {
		m, _ := entry.(map[string]any)
		opts, _ := m["oneOf"].([]any)
		// 1 "none" option + one option per field.
		if got, want := len(opts), len(wantGroups[i])+1; got != want {
			t.Errorf("Book oneof group %d: want %d options, got %d", i, want, got)
			continue
		}
		// First option is the "none of the fields are set" guard. It must
		// pin type=object.
		none, _ := opts[0].(map[string]any)
		if got, _ := none["type"].(string); got != "object" {
			t.Errorf("Book oneof group %d: guard type = %v, want object", i, none["type"])
		}
		not, _ := none["not"].(map[string]any)
		if _, ok := not["anyOf"]; !ok {
			t.Errorf("Book oneof group %d: first option should be {not: {anyOf:...}}, got %v", i, none)
		}
		// Remaining options each require exactly one field of the group
		// AND embed that field's typed property schema.
		seen := map[string]bool{}
		for _, opt := range opts[1:] {
			o, _ := opt.(map[string]any)
			if got, _ := o["type"].(string); got != "object" {
				t.Errorf("Book oneof group %d: branch type = %v, want object", i, o["type"])
			}
			req, _ := o["required"].([]any)
			if len(req) != 1 {
				t.Errorf("Book oneof group %d: required must have 1 entry, got %v", i, req)
				continue
			}
			fname := req[0].(string)
			seen[fname] = true
			branchProps, _ := o["properties"].(map[string]any)
			propSchema, _ := branchProps[fname].(map[string]any)
			if propSchema == nil {
				t.Errorf("Book oneof group %d: branch for %q must embed a property schema, got %v", i, fname, branchProps)
				continue
			}
			// All four fields in this test fixture are strings.
			if got, _ := propSchema["type"].(string); got != "string" {
				t.Errorf("Book oneof group %d: branch %q properties.%s.type = %v, want string", i, fname, fname, got)
			}
		}
		for f := range wantGroups[i] {
			if !seen[f] {
				t.Errorf("Book oneof group %d: missing required option for %q", i, f)
			}
		}
	}
	// A single-group case would be hoisted to top-level oneOf instead of
	// allOf; the multi-group case must NOT have a top-level oneOf.
	if _, ok := book["oneOf"]; ok {
		t.Errorf("Book: multi-group message must not have top-level oneOf")
	}
}

// TestGenerate_DeprecatedFileCascade exercises the file-level cascade rule
// for the `deprecated` option: when the proto file itself is marked
// `option deprecated = true`, every method, message, enum, and field
// defined in that file must end up flagged `deprecated: true` in the
// generated spec, without needing per-element opt-in.
func TestGenerate_DeprecatedFileCascade(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/deprecated.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Method cascade: LegacyService.LegacyRead is not self-deprecated but
	// its enclosing file is, so the operation must be flagged.
	paths, _ := doc["paths"].(map[string]any)
	legacyGet, _ := paths["/v1/legacy"].(map[string]any)
	op, _ := legacyGet["get"].(map[string]any)
	if op == nil {
		t.Fatal("missing GET /v1/legacy operation")
	}
	if got, _ := op["deprecated"].(bool); !got {
		t.Errorf("LegacyRead: want deprecated:true via file cascade, got %v", op["deprecated"])
	}

	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)

	// Message cascade: LegacyMessage is not self-deprecated.
	msg, _ := schemas["legacy.v1.LegacyMessage"].(map[string]any)
	if msg == nil {
		t.Fatal("missing LegacyMessage component schema")
	}
	if got, _ := msg["deprecated"].(bool); !got {
		t.Errorf("LegacyMessage: want deprecated:true via file cascade, got %v", msg["deprecated"])
	}

	// Field cascade: legacy_field and legacy_enum inside LegacyMessage
	// are not self-deprecated. The enum reference triggers an allOf
	// wrapper so the deprecated flag has somewhere to land next to the
	// $ref; the scalar string lands directly on the inline schema.
	msgProps, _ := msg["properties"].(map[string]any)
	scalarProp, _ := msgProps["legacyField"].(map[string]any)
	if got, _ := scalarProp["deprecated"].(bool); !got {
		t.Errorf("LegacyMessage.legacyField: want deprecated:true via file cascade, got %v", scalarProp["deprecated"])
	}
	enumProp, _ := msgProps["legacyEnum"].(map[string]any)
	// For a $ref, fieldDeprecated triggers an allOf wrap carrying the flag.
	if _, isRef := enumProp["$ref"]; isRef {
		t.Errorf("LegacyMessage.legacyEnum: expected allOf wrapper to carry deprecated flag, got bare $ref: %v", enumProp)
	}
	allOfWrap, _ := enumProp["allOf"].([]any)
	if len(allOfWrap) == 0 {
		t.Errorf("LegacyMessage.legacyEnum: expected allOf wrap for deprecated $ref, got %v", enumProp)
	}
	if got, _ := enumProp["deprecated"].(bool); !got {
		t.Errorf("LegacyMessage.legacyEnum: want deprecated:true on allOf wrapper, got %v", enumProp["deprecated"])
	}
	// Description on a wrapped $ref must sit on the OUTER schema, next to
	// the deprecated flag, not on the inner $ref entry. Locks down the
	// placement choice so a future refactor doesn't silently move it.
	if enumProp["description"] != "Outer-wrapper description on a deprecated $ref." {
		t.Errorf("LegacyMessage.legacyEnum.description: want annotated value on outer wrapper, got %v", enumProp["description"])
	}
	if len(allOfWrap) > 0 {
		inner, _ := allOfWrap[0].(map[string]any)
		if _, hasInnerDesc := inner["description"]; hasInnerDesc {
			t.Errorf("LegacyMessage.legacyEnum.allOf[0]: description must not be duplicated on inner $ref entry, got %v", inner)
		}
	}

	// Enum cascade: LegacyEnum is not self-deprecated.
	enum, _ := schemas["legacy.v1.LegacyEnum"].(map[string]any)
	if enum == nil {
		t.Fatal("missing LegacyEnum component schema")
	}
	if got, _ := enum["deprecated"].(bool); !got {
		t.Errorf("LegacyEnum: want deprecated:true via file cascade, got %v", enum["deprecated"])
	}
}

// TestGenerate_CustomAnnotations exercises the four openapiv3 custom
// annotations (document, operation, message schema, field schema). It
// locks down that annotation values take precedence over comment-derived
// and default values, and that field-level title force an
// allOf wrapper when the field type is a $ref.
func TestGenerate_CustomAnnotations(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/annotations.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// 1. File-level openapiv3_document replaces the default Info fields and
	// installs servers and externalDocs.
	info, _ := doc["info"].(map[string]any)
	for k, want := range map[string]string{
		"title":          "Annotated API",
		"summary":        "An API demonstrating openapiv3 annotations.",
		"description":    "Used by the generator test suite.",
		"version":        "2.0.0",
		"termsOfService": "https://example.com/tos",
	} {
		if got, _ := info[k].(string); got != want {
			t.Errorf("info.%s: want %q, got %q", k, want, got)
		}
	}
	contact, _ := info["contact"].(map[string]any)
	if contact["name"] != "API Team" || contact["email"] != "team@example.com" {
		t.Errorf("info.contact mismatch: %v", contact)
	}
	license, _ := info["license"].(map[string]any)
	if license["name"] != "Apache-2.0" || license["identifier"] != "Apache-2.0" {
		t.Errorf("info.license mismatch: %v", license)
	}
	servers, _ := doc["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("servers: want 1, got %v", servers)
	}
	server, _ := servers[0].(map[string]any)
	if server["url"] != "https://api.example.com/v1" || server["description"] != "Production" {
		t.Errorf("servers[0] mismatch: %v", server)
	}
	extDocs, _ := doc["externalDocs"].(map[string]any)
	if extDocs["url"] != "https://example.com/external" {
		t.Errorf("externalDocs mismatch: %v", extDocs)
	}
	// 1a. Document-level and info-level extensions render as top-level "x-*"
	// keys on the document and info objects respectively.
	if doc["x-api-id"] != "abc-123" {
		t.Errorf("doc[x-api-id]: want %q, got %v", "abc-123", doc["x-api-id"])
	}
	infoLogo, _ := info["x-logo"].(map[string]any)
	if infoLogo["url"] != "https://example.com/logo.png" {
		t.Errorf("info[x-logo]: want logo url, got %v", info["x-logo"])
	}

	// 2. Method-level openapiv3_operation overrides summary/description,
	// replaces tags with the annotated list, sets operationId and externalDocs,
	// and forces deprecated=true.
	paths, _ := doc["paths"].(map[string]any)
	pi, _ := paths["/v1/widgets/{id}"].(map[string]any)
	op, _ := pi["get"].(map[string]any)
	if op == nil {
		t.Fatal("missing GET /v1/widgets/{id} operation")
	}
	if op["summary"] != "Fetch a widget." {
		t.Errorf("operation summary: want annotated value, got %v", op["summary"])
	}
	if op["description"] != "Loads a widget by its unique id." {
		t.Errorf("operation description: want annotated value, got %v", op["description"])
	}
	if op["operationId"] != "getWidgetById" {
		t.Errorf("operationId: want annotated value, got %v", op["operationId"])
	}
	if got, _ := op["deprecated"].(bool); !got {
		t.Errorf("deprecated: want true via annotation, got %v", op["deprecated"])
	}
	tags, _ := op["tags"].([]any)
	if len(tags) != 2 || tags[0] != "Widgets" || tags[1] != "Inventory" {
		t.Errorf("tags: want [Widgets Inventory] from annotation, got %v", tags)
	}
	opExtDocs, _ := op["externalDocs"].(map[string]any)
	if opExtDocs["url"] != "https://example.com/docs/get-widget" {
		t.Errorf("operation externalDocs: want annotated URL, got %v", opExtDocs)
	}
	opServers, _ := op["servers"].([]any)
	if len(opServers) != 1 {
		t.Fatalf("operation.servers: want 1 entry from annotation, got %v", op["servers"])
	}
	opServer, _ := opServers[0].(map[string]any)
	if opServer["url"] != "https://api.example.com/widgets" || opServer["description"] != "Widget shard." {
		t.Errorf("operation.servers[0] mismatch: %v", opServer)
	}
	// 2a. A valid "x-*" extension on the operation renders inline; an entry
	// whose key is missing the "x-" prefix is dropped rather than failing
	// generation.
	if got, want := op["x-rate-limit"], float64(100); got != want {
		t.Errorf("operation[x-rate-limit]: want %v, got %v", want, got)
	}
	if _, ok := op["rate-limit-invalid"]; ok {
		t.Errorf("operation: extension key without \"x-\" prefix must be dropped, got %v", op["rate-limit-invalid"])
	}

	// 3. Message-level openapiv3_schema sets title and description on the
	// Widget component schema.
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	widget, _ := schemas["ann.v1.Widget"].(map[string]any)
	if widget == nil {
		t.Fatal("missing ann.v1.Widget component schema")
	}
	if widget["title"] != "Widget" {
		t.Errorf("Widget.title: want annotated value, got %v", widget["title"])
	}
	if widget["description"] != "A widget, annotated." {
		t.Errorf("Widget.description: want annotated value, got %v", widget["description"])
	}
	if got, want := widget["x-internal"], true; got != want {
		t.Errorf("Widget[x-internal]: want %v, got %v", want, got)
	}

	detail, _ := schemas["ann.v1.WidgetDetail"].(map[string]any)
	if detail["title"] != "Widget Detail" {
		t.Errorf("WidgetDetail.title: want annotated value, got %v", detail["title"])
	}
	if got, _ := detail["deprecated"].(bool); !got {
		t.Errorf("WidgetDetail.deprecated: want true via annotation, got %v", detail["deprecated"])
	}

	// 4. Field-level openapiv3_field annotations attach description and
	// title to the inline property schema.
	widgetProps, _ := widget["properties"].(map[string]any)
	idProp, _ := widgetProps["id"].(map[string]any)
	if idProp["description"] != "Unique widget identifier." {
		t.Errorf("Widget.id.description: want annotated value, got %v", idProp["description"])
	}
	countProp, _ := widgetProps["count"].(map[string]any)
	if countProp["title"] != "Count" {
		t.Errorf("Widget.count.title: want annotated value, got %v", countProp["title"])
	}
	if countProp["x-count-unit"] != "items" {
		t.Errorf("Widget.count[x-count-unit]: want %q, got %v", "items", countProp["x-count-unit"])
	}

	// 5. Field annotation on a $ref-typed field (detail) carries description
	// via the $ref sibling; title forces an allOf wrapper.
	detailProp, _ := widgetProps["detail"].(map[string]any)
	if _, isDirectRef := detailProp["$ref"]; isDirectRef {
		t.Errorf("Widget.detail: want allOf wrapper since annotation sets title, got bare $ref: %v", detailProp)
	}
	if detailProp["title"] != "Detail" {
		t.Errorf("Widget.detail.title: want annotated value on wrapper, got %v", detailProp["title"])
	}
	if detailProp["description"] != "Override for the referenced detail." {
		t.Errorf("Widget.detail.description: want annotated value on wrapper, got %v", detailProp["description"])
	}
	allOfWrap, _ := detailProp["allOf"].([]any)
	if len(allOfWrap) != 1 {
		t.Fatalf("Widget.detail.allOf: want 1 entry, got %v", detailProp["allOf"])
	}
	allOfEntry, _ := allOfWrap[0].(map[string]any)
	if allOfEntry["$ref"] != "#/components/schemas/ann.v1.WidgetDetail" {
		t.Errorf("Widget.detail.allOf[0]: want $ref to WidgetDetail, got %v", allOfEntry)
	}

	// 6. A $ref-typed field without an annotation remains a plain $ref.
	plainProp, _ := widgetProps["plain"].(map[string]any)
	if plainProp["$ref"] != "#/components/schemas/ann.v1.WidgetDetail" {
		t.Errorf("Widget.plain: want bare $ref, got %v", plainProp)
	}

	// 7. A $ref-typed field whose annotation sets only `description` must
	// stay a plain $ref with description as a sibling — description is
	// allowed next to $ref in OpenAPI 3.1.0, so no allOf wrapper is needed.
	refDescProp, _ := widgetProps["refDescOnly"].(map[string]any)
	if refDescProp["$ref"] != "#/components/schemas/ann.v1.WidgetDetail" {
		t.Errorf("Widget.refDescOnly: want plain $ref with description sibling, got %v", refDescProp)
	}
	if refDescProp["description"] != "Description-only override for a referenced field." {
		t.Errorf("Widget.refDescOnly.description: want annotated value as $ref sibling, got %v", refDescProp["description"])
	}
	if _, hasAllOf := refDescProp["allOf"]; hasAllOf {
		t.Errorf("Widget.refDescOnly: description-only annotation must not force allOf wrapper, got %v", refDescProp)
	}

	// 7a. A field annotation with `deprecated: true` on an inline scalar
	// flips the inline schema's deprecated flag without forcing a wrapper.
	legacyProp, _ := widgetProps["legacy"].(map[string]any)
	if got, _ := legacyProp["deprecated"].(bool); !got {
		t.Errorf("Widget.legacy.deprecated: want true via annotation, got %v", legacyProp["deprecated"])
	}
	if _, hasAllOf := legacyProp["allOf"]; hasAllOf {
		t.Errorf("Widget.legacy: deprecated-on-scalar annotation must not force allOf wrapper, got %v", legacyProp)
	}

	// 7b. A field annotation with `deprecated: true` on a $ref-typed field
	// forces an allOf wrapper carrying the flag, even with no title.
	legacyRefProp, _ := widgetProps["legacyRef"].(map[string]any)
	if _, isDirectRef := legacyRefProp["$ref"]; isDirectRef {
		t.Errorf("Widget.legacyRef: want allOf wrapper since annotation sets deprecated, got bare $ref: %v", legacyRefProp)
	}
	if got, _ := legacyRefProp["deprecated"].(bool); !got {
		t.Errorf("Widget.legacyRef.deprecated: want true on allOf wrapper, got %v", legacyRefProp["deprecated"])
	}
	legacyRefAllOf, _ := legacyRefProp["allOf"].([]any)
	if len(legacyRefAllOf) != 1 {
		t.Fatalf("Widget.legacyRef.allOf: want 1 entry, got %v", legacyRefProp["allOf"])
	}
	legacyRefEntry, _ := legacyRefAllOf[0].(map[string]any)
	if legacyRefEntry["$ref"] != "#/components/schemas/ann.v1.WidgetDetail" {
		t.Errorf("Widget.legacyRef.allOf[0]: want $ref to WidgetDetail, got %v", legacyRefEntry)
	}

	// 7c. A field annotation that sets only `extensions` on a $ref-typed
	// field forces an allOf wrapper too — extensions can't sit as a $ref
	// sibling any more than title or deprecated can — and the extension
	// itself renders on the wrapper.
	extendedProp, _ := widgetProps["extended"].(map[string]any)
	if _, isDirectRef := extendedProp["$ref"]; isDirectRef {
		t.Errorf("Widget.extended: want allOf wrapper since annotation sets extensions, got bare $ref: %v", extendedProp)
	}
	if extendedProp["x-extra"] != "field-level extension" {
		t.Errorf("Widget.extended[x-extra]: want annotated value on wrapper, got %v", extendedProp["x-extra"])
	}
	extendedAllOf, _ := extendedProp["allOf"].([]any)
	if len(extendedAllOf) != 1 {
		t.Fatalf("Widget.extended.allOf: want 1 entry, got %v", extendedProp["allOf"])
	}
	extendedEntry, _ := extendedAllOf[0].(map[string]any)
	if extendedEntry["$ref"] != "#/components/schemas/ann.v1.WidgetDetail" {
		t.Errorf("Widget.extended.allOf[0]: want $ref to WidgetDetail, got %v", extendedEntry)
	}

	// 8. Document-level tags merge with service-derived tags. The fixture
	// declares three tags ("Widgets", "Inventory", "WidgetService"); the
	// last collides with the service name and must suppress the default
	// service tag so the annotation's description wins. The operation's
	// own tag override ("Widgets", "Inventory") is satisfied by the
	// top-level entries, so no tag referenced by the operation is orphaned.
	topTags, _ := doc["tags"].([]any)
	byName := map[string]map[string]any{}
	for _, tg := range topTags {
		m, _ := tg.(map[string]any)
		if n, _ := m["name"].(string); n != "" {
			byName[n] = m
		}
	}
	for name, want := range map[string]string{
		"Widgets":       "Widget-related operations.",
		"Inventory":     "Inventory tracking.",
		"WidgetService": "Override for the service-derived tag.",
	} {
		got, ok := byName[name]
		if !ok {
			t.Errorf("doc.tags: missing %q, got %v", name, byName)
			continue
		}
		if got["description"] != want {
			t.Errorf("doc.tags[%q].description: want %q, got %v", name, want, got["description"])
		}
	}
	// Each name must appear exactly once — the WidgetService default must
	// not duplicate the annotation entry.
	counts := map[string]int{}
	for _, tg := range topTags {
		m, _ := tg.(map[string]any)
		if n, _ := m["name"].(string); n != "" {
			counts[n]++
		}
	}
	for name, c := range counts {
		if c != 1 {
			t.Errorf("doc.tags[%q]: want 1 entry, got %d", name, c)
		}
	}
	// The "Widgets" tag carries externalDocs from the annotation.
	widgetsTag := byName["Widgets"]
	widgetsExt, _ := widgetsTag["externalDocs"].(map[string]any)
	if widgetsExt["url"] != "https://example.com/docs/widgets" {
		t.Errorf("doc.tags[Widgets].externalDocs: want annotated URL, got %v", widgetsExt)
	}
	// The "Inventory" tag carries an "x-*" extension from the annotation.
	inventoryTag := byName["Inventory"]
	if inventoryTag["x-tag-color"] != "blue" {
		t.Errorf("doc.tags[Inventory][x-tag-color]: want %q, got %v", "blue", inventoryTag["x-tag-color"])
	}
}

// TestGenerate_ServiceTagAnnotation covers the service-level openapiv3_tag
// annotation: it overrides the name and metadata of the tag generated for a
// service, and operations of that service default to the overridden name.
func TestGenerate_ServiceTagAnnotation(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/service_tag.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Tags  json.RawMessage `json:"tags"`
		Paths map[string]map[string]struct {
			Tags []string `json:"tags"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	assertJSONEqual(t, doc.Tags, []byte(`[
		{
			"name": "Widgets",
			"description": "Widget operations.",
			"externalDocs": {"description": "Widget guide.", "url": "https://example.com/docs/widgets"},
			"x-tag-color": "blue"
		},
		{"name": "GadgetService", "description": "Gadget operations."},
		{"name": "OrderService"}
	]`))

	for path, want := range map[string]string{
		"/v1/widgets/{id}": "Widgets",
		"/v1/gadgets/{id}": "GadgetService",
		"/v1/orders/{id}":  "OrderService",
	} {
		if got := doc.Paths[path]["get"].Tags; !slices.Equal(got, []string{want}) {
			t.Errorf("GET %s tags: want [%s], got %v", path, want, got)
		}
	}
}

// TestGenerate_Security covers security schemes declared through
// openapiv3_document.components and security requirements set on the
// document and on individual operations.
func TestGenerate_Security(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/security.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			SecuritySchemes json.RawMessage `json:"securitySchemes"`
		} `json:"components"`
		Security json.RawMessage `json:"security"`
		Paths    map[string]map[string]struct {
			Security json.RawMessage `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	assertJSONEqual(t, doc.Components.SecuritySchemes, []byte(`{
		"api_key": {"type": "apiKey", "name": "X-API-Key", "in": "header"},
		"bearer": {"type": "http", "description": "JWT bearer token.", "scheme": "bearer", "bearerFormat": "JWT"},
		"mtls": {"type": "mutualTLS"},
		"oauth": {
			"type": "oauth2",
			"flows": {
				"clientCredentials": {"tokenUrl": "https://auth.example.com/token", "scopes": {}},
				"authorizationCode": {
					"authorizationUrl": "https://auth.example.com/authorize",
					"tokenUrl": "https://auth.example.com/token",
					"scopes": {"things:read": "Read things.", "things:write": "Modify things."}
				}
			}
		},
		"oidc": {"type": "openIdConnect", "openIdConnectUrl": "https://auth.example.com/.well-known/openid-configuration"}
	}`))
	assertJSONEqual(t, doc.Security, []byte(`[{"bearer": []}]`))

	// Without an override, the operation inherits the document-level
	// requirement, so it must not repeat it.
	if sec := doc.Paths["/v1/things/{id}"]["get"].Security; sec != nil {
		t.Errorf("GET /v1/things/{id} security: want none, got %s", sec)
	}
	assertJSONEqual(t, doc.Paths["/v1/things/{id}"]["put"].Security,
		[]byte(`[{"oauth": ["things:read", "things:write"]}, {"api_key": []}]`))
	// An empty requirement makes security optional for the operation.
	assertJSONEqual(t, doc.Paths["/v1/health"]["get"].Security, []byte(`[{}]`))
}

// TestGenerate_HeaderCookieParameters checks that header and cookie
// parameters from openapiv3_operation follow the generated path and query
// parameters on every binding of the method, in annotation order.
func TestGenerate_HeaderCookieParameters(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/header_cookie_parameters.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Paths map[string]map[string]struct {
			Parameters json.RawMessage `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	want := []byte(`[
		{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
		{"name": "filter", "in": "query", "schema": {"type": "string"}},
		{"name": "X-Request-Id", "in": "header", "description": "Correlates the request across services.", "required": true, "schema": {"type": "string", "format": "uuid"}},
		{"name": "X-Page-Size", "in": "header", "schema": {"type": "integer", "format": "int32"}},
		{"name": "X-Weight", "in": "header", "schema": {"type": "number", "format": "double"}},
		{"name": "X-Dry-Run", "in": "header", "deprecated": true, "schema": {"type": "boolean"}},
		{"name": "X-Tenant", "in": "header", "schema": {"type": "string"}},
		{"name": "session", "in": "cookie", "required": true, "schema": {"type": "string"}},
		{"name": "Session", "in": "cookie", "schema": {"type": "string"}},
		{"name": "x-request-id", "in": "cookie", "schema": {"type": "string"}},
		{"name": "Authorization", "in": "cookie", "schema": {"type": "string"}}
	]`)
	assertJSONEqual(t, doc.Paths["/v1/things/{id}"]["get"].Parameters, want)
	assertJSONEqual(t, doc.Paths["/v1/items/{id}"]["get"].Parameters, want)
	// A method without the annotation keeps only its derived parameters.
	assertJSONEqual(t, doc.Paths["/v1/things/{id}"]["delete"].Parameters, []byte(`[
		{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
		{"name": "filter", "in": "query", "schema": {"type": "string"}}
	]`))
}

// TestGenerate_ComponentParameters checks that parameters declared under
// openapiv3_document.components are emitted under components.parameters,
// and that operations referencing them get a $ref in annotation order.
func TestGenerate_ComponentParameters(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_parameters.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Parameters json.RawMessage `json:"parameters"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Parameters json.RawMessage `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Declared parameters are emitted even when no operation uses them.
	assertJSONEqual(t, doc.Components.Parameters, []byte(`{
		"Session": {"name": "session", "in": "cookie", "schema": {"type": "string"}},
		"TenantId": {"name": "X-Tenant-Id", "in": "header", "description": "Tenant the request runs as.", "required": true, "schema": {"type": "string", "format": "uuid"}},
		"Unused.v1": {"name": "X-Unused", "in": "header", "schema": {"type": "integer"}}
	}`))
	assertJSONEqual(t, doc.Paths["/v1/things/{id}"]["get"].Parameters, []byte(`[
		{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
		{"$ref": "#/components/parameters/TenantId"},
		{"name": "X-Dry-Run", "in": "header", "schema": {"type": "boolean"}},
		{"$ref": "#/components/parameters/Session"}
	]`))
	assertJSONEqual(t, doc.Paths["/v1/things/{id}"]["delete"].Parameters, []byte(`[
		{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
		{"$ref": "#/components/parameters/TenantId"}
	]`))
}

func TestConvertParameters_Errors(t *testing.T) {
	t.Parallel()

	components := map[string]*Parameter{
		"TenantId": {Name: "X-Tenant-Id", In: "header"},
		"Session":  {Name: "session", In: "cookie"},
	}
	cases := []struct {
		name    string
		params  []string
		wantErr string
	}{
		{
			name:    "ref with name",
			params:  []string{`ref: "TenantId" name: "X-Other"`},
			wantErr: `parameters[0]: ref "TenantId" can't be combined with other fields`,
		},
		{
			name:    "ref with in",
			params:  []string{`ref: "TenantId" in: IN_HEADER`},
			wantErr: `parameters[0]: ref "TenantId" can't be combined with other fields`,
		},
		{
			name:    "ref with description",
			params:  []string{`ref: "TenantId" description: "x"`},
			wantErr: `parameters[0]: ref "TenantId" can't be combined with other fields`,
		},
		{
			name:    "undeclared ref",
			params:  []string{`ref: "Missing"`},
			wantErr: `parameters[0]: references undeclared component parameter "Missing"`,
		},
		{
			name:    "ref duplicates inline header",
			params:  []string{`name: "x-tenant-id" in: IN_HEADER`, `ref: "TenantId"`},
			wantErr: `parameters[1]: duplicates header parameter "x-tenant-id" at parameters[0]`,
		},
		{
			name:    "inline cookie duplicates ref",
			params:  []string{`ref: "Session"`, `name: "session" in: IN_COOKIE`},
			wantErr: `parameters[1]: duplicates cookie parameter "session" at parameters[0]`,
		},
		{
			name:    "same ref twice",
			params:  []string{`ref: "Session"`, `ref: "Session"`},
			wantErr: `parameters[1]: duplicates cookie parameter "session" at parameters[0]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var params []*options.Parameter
			for _, text := range tc.params {
				params = append(params, textParameter(t, text))
			}
			_, err := convertParameters(params, components, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestConvertComponentParameters_Errors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		key     string
		param   string
		wantErr string
	}{
		{
			name:    "ref on a component",
			key:     "TenantId",
			param:   `ref: "Other"`,
			wantErr: `parameters["TenantId"]: ref is not allowed on a component parameter`,
		},
		{
			name:    "missing name",
			key:     "TenantId",
			param:   `in: IN_HEADER`,
			wantErr: `parameters["TenantId"]: name is required`,
		},
		{
			name:    "missing in",
			key:     "TenantId",
			param:   `name: "X-Tenant-Id"`,
			wantErr: `parameters["TenantId"]: in is required`,
		},
		{
			name:    "reserved header",
			key:     "Auth",
			param:   `name: "Authorization" in: IN_HEADER`,
			wantErr: `parameters["Auth"]: header parameter "Authorization" is ignored`,
		},
		{
			name:    "invalid key",
			key:     "Tenant/Id",
			param:   `name: "X-Tenant-Id" in: IN_HEADER`,
			wantErr: `parameters["Tenant/Id"]: name may only contain`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := convertComponentParameters(map[string]*options.Parameter{tc.key: textParameter(t, tc.param)}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// textParameter parses an options.Parameter from prototext.
func textParameter(t *testing.T, text string) *options.Parameter {
	t.Helper()
	p := new(options.Parameter)
	if err := prototext.Unmarshal([]byte(text), p); err != nil {
		t.Fatalf("unmarshal parameter %q: %v", text, err)
	}
	return p
}

// TestGenerate_AnnotationErrors covers the spec-required-field validations
// and the cross-operation invariants (operationId uniqueness, tag references
// resolving). One sub-case per failure mode keeps the error messages
// readable when one of these fixtures drifts.
func TestGenerate_AnnotationErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		fixture string
		// substring expected in the returned error message.
		wantErr string
	}{
		{
			name:    "license missing name",
			fixture: "testdata/license_missing_name.prototext",
			wantErr: "license: name is required",
		},
		{
			name:    "document server missing url",
			fixture: "testdata/server_missing_url.prototext",
			wantErr: "servers[0]: server: url is required",
		},
		{
			name:    "document external_docs missing url",
			fixture: "testdata/external_docs_missing_url.prototext",
			wantErr: "external_docs: url is required",
		},
		{
			name:    "document tag missing name",
			fixture: "testdata/tag_missing_name.prototext",
			wantErr: "tags[0]: name is required",
		},
		{
			name:    "duplicate operationId",
			fixture: "testdata/duplicate_operation_id.prototext",
			wantErr: `duplicate operationId "duplicateId"`,
		},
		{
			name:    "operation references undeclared tag",
			fixture: "testdata/orphan_operation_tag.prototext",
			wantErr: `references undeclared tag "Undeclared"`,
		},
		{
			name:    "operation references undeclared security scheme",
			fixture: "testdata/undeclared_security_scheme.prototext",
			wantErr: `security[0]: references undeclared security scheme "undeclared"`,
		},
		{
			name:    "operation parameter missing name",
			fixture: "testdata/parameter_missing_name.prototext",
			wantErr: "openapiv3 operation BadService.Get: parameters[0]: name is required",
		},
		{
			name:    "operation parameter missing in",
			fixture: "testdata/parameter_missing_in.prototext",
			wantErr: "openapiv3 operation BadService.Get: parameters[0]: in is required",
		},
		{
			name:    "operation header parameters differing only in case",
			fixture: "testdata/duplicate_header_parameter.prototext",
			wantErr: `parameters[1]: duplicates header parameter "X-Trace-Id" at parameters[0]`,
		},
		{
			name:    "operation cookie parameters with the same name",
			fixture: "testdata/duplicate_cookie_parameter.prototext",
			wantErr: `parameters[1]: duplicates cookie parameter "session" at parameters[0]`,
		},
		{
			name:    "operation header parameter OpenAPI ignores",
			fixture: "testdata/reserved_header_parameter.prototext",
			wantErr: `parameters[0]: header parameter "content-type" is ignored by OpenAPI 3.1.0`,
		},
		{
			name:    "operation references undeclared component parameter",
			fixture: "testdata/undeclared_component_parameter.prototext",
			wantErr: `openapiv3 operation ParamsService.Get: parameters[2]: references undeclared component parameter "Missing"`,
		},
		{
			name:    "operation references undeclared component response",
			fixture: "testdata/undeclared_component_response.prototext",
			wantErr: `openapiv3 operation FooService.Delete: responses["404"]: references undeclared component response "Missing"`,
		},
		{
			name:    "response references undeclared component header",
			fixture: "testdata/undeclared_component_header.prototext",
			wantErr: `openapiv3 operation FooService.Get: responses["200"].headers["RateLimit-Remaining"]: references undeclared component header "Missing"`,
		},
		{
			name:    "service tag external_docs missing url",
			fixture: "testdata/service_tag_external_docs_missing_url.prototext",
			wantErr: "openapiv3 service BadService: external_docs: url is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := loadRequest(t, tc.fixture)
			gotErr := runGeneratorExpectError(t, req)
			if !strings.Contains(gotErr, tc.wantErr) {
				t.Errorf("error: want substring %q, got %q", tc.wantErr, gotErr)
			}
		})
	}
}

// TestGenerate_EmptyAnnotations locks down the "all sub-fields empty means
// no-op" semantics for each of the four openapiv3 extensions. An empty
// annotation is indistinguishable from no annotation at all as far as the
// generated document is concerned — every value must come from the
// generator defaults.
func TestGenerate_EmptyAnnotations(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/empty_annotations.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Document: empty openapiv3_document leaves Info.title = file basename
	// and version = "1.0.0" (the defaults from NewDocument).
	info, _ := doc["info"].(map[string]any)
	if info["title"] != "empty" {
		t.Errorf("info.title: want file-derived default %q, got %v", "empty", info["title"])
	}
	if info["version"] != "1.0.0" {
		t.Errorf("info.version: want default %q, got %v", "1.0.0", info["version"])
	}
	if _, hasLicense := info["license"]; hasLicense {
		t.Errorf("info.license: empty annotation must not emit a license, got %v", info["license"])
	}
	if _, hasServers := doc["servers"]; hasServers {
		t.Errorf("servers: empty annotation must not emit servers, got %v", doc["servers"])
	}

	// Operation: empty openapiv3_operation leaves the generator-derived
	// operationId, the service-name tag, and deprecated=false (omitted).
	paths, _ := doc["paths"].(map[string]any)
	pi, _ := paths["/v1/things/{id}"].(map[string]any)
	op, _ := pi["get"].(map[string]any)
	if op == nil {
		t.Fatal("missing GET /v1/things/{id} operation")
	}
	if op["operationId"] != "ThingService_GetThing" {
		t.Errorf("operationId: want generator default, got %v", op["operationId"])
	}
	tags, _ := op["tags"].([]any)
	if len(tags) != 1 || tags[0] != "ThingService" {
		t.Errorf("operation.tags: want [ThingService] from service default, got %v", tags)
	}
	if _, hasDeprecated := op["deprecated"]; hasDeprecated {
		t.Errorf("operation.deprecated: empty annotation must not set the flag, got %v", op["deprecated"])
	}
	if _, hasSummary := op["summary"]; hasSummary {
		t.Errorf("operation.summary: want empty (no comments, empty annotation), got %v", op["summary"])
	}

	// Message schema: empty openapiv3_schema leaves title/description unset.
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	thing, _ := schemas["empty.v1.Thing"].(map[string]any)
	if thing == nil {
		t.Fatal("missing empty.v1.Thing component schema")
	}
	if _, hasTitle := thing["title"]; hasTitle {
		t.Errorf("Thing.title: empty annotation must not set title, got %v", thing["title"])
	}
	if _, hasDesc := thing["description"]; hasDesc {
		t.Errorf("Thing.description: empty annotation must not set description, got %v", thing["description"])
	}

	// Field schema: empty openapiv3_field on Thing.id leaves the scalar
	// inline schema untouched (no title, no description, no allOf wrap).
	thingProps, _ := thing["properties"].(map[string]any)
	idProp, _ := thingProps["id"].(map[string]any)
	if idProp["type"] != "string" {
		t.Errorf("Thing.id.type: want string, got %v", idProp["type"])
	}
	if _, hasTitle := idProp["title"]; hasTitle {
		t.Errorf("Thing.id.title: empty annotation must not set title, got %v", idProp["title"])
	}
	if _, hasDesc := idProp["description"]; hasDesc {
		t.Errorf("Thing.id.description: empty annotation must not set description, got %v", idProp["description"])
	}
	if _, hasAllOf := idProp["allOf"]; hasAllOf {
		t.Errorf("Thing.id: empty annotation must not force allOf wrap, got %v", idProp)
	}
}

// TestGenerate_SimpleEcho is the end-to-end smoke test: load a hand-rolled
// CodeGeneratorRequest from prototext, run the generator, and compare the
// JSON output against a golden.
//
// Comparison is semantic (parse both sides into any), not byte-equal: that
// keeps the test stable while we iterate on map iteration order. The next
// step beyond this PoC would be to lock down ordering for components.schemas
// and switch to byte equality.
func TestGenerate_SimpleEcho(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/simple_echo.prototext")
	got := runGenerator(t, req)

	want, err := os.ReadFile("testdata/simple_echo.openapi.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}

	assertJSONEqual(t, got, want)
}

// TestGenerate_DisableDefaultErrors verifies that when DisableDefaultErrors is
// set on the registry, no default error response (google.rpc.Status) is
// injected into the operations, and the google.rpc.Status component schema is
// also absent from the document.
func TestGenerate_DisableDefaultErrors(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/simple_echo.prototext")

	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}
	reg.SetDisableDefaultErrors(true)

	var targets []*descriptor.File
	for _, name := range req.FileToGenerate {
		f, err := reg.LookupFile(name)
		if err != nil {
			t.Fatalf("lookup %s: %v", name, err)
		}
		targets = append(targets, f)
	}
	out, err := Generate(reg, targets)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("expected 1 output file, got %d", len(out))
	}

	var doc map[string]any
	if err := json.Unmarshal([]byte(out[0].GetContent()), &doc); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}

	// No operation should have a default response when disable_default_errors=true.
	paths, _ := doc["paths"].(map[string]any)
	for urlPath, item := range paths {
		m, _ := item.(map[string]any)
		for method, op := range m {
			o, _ := op.(map[string]any)
			responses, _ := o["responses"].(map[string]any)
			if _, ok := responses["default"]; ok {
				t.Errorf("%s %s: unexpected default response when disable_default_errors=true", method, urlPath)
			}
		}
	}

	// The google.rpc.Status component schema must not be present either.
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	if _, ok := schemas["google.rpc.Status"]; ok {
		t.Errorf("google.rpc.Status component schema must be absent when disable_default_errors=true")
	}
}

// TestGenerate_StatusField checks that the google.rpc.Status component is the
// same whether a message of the API uses it or only the default error response
// does. openapiv3-merge refuses to combine two files whose components differ.
func TestGenerate_StatusField(t *testing.T) {
	t.Parallel()

	statusSchema := func(fixture string) any {
		var doc struct {
			Components struct {
				Schemas map[string]any `json:"schemas"`
			} `json:"components"`
		}
		got := runGenerator(t, loadRequest(t, fixture))
		if err := json.Unmarshal(got, &doc); err != nil {
			t.Fatalf("unmarshal output: %v", err)
		}
		schema, ok := doc.Components.Schemas["google.rpc.Status"]
		if !ok {
			t.Fatalf("%s: missing google.rpc.Status component schema", fixture)
		}
		return schema
	}

	want := statusSchema("testdata/simple_echo.prototext")
	got := statusSchema("testdata/status_field.prototext")
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("google.rpc.Status differs between files (-error response only +message field):\n%s", diff)
	}
}

// TestGenerate_AllowDeleteBody verifies that with allow_delete_body set, a
// DELETE binding with a body gets a requestBody. The body fields must not
// leak into the query parameters.
func TestGenerate_AllowDeleteBody(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/delete_body.prototext")

	reg := descriptor.NewRegistry()
	reg.SetAllowDeleteBody(true)
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}

	var targets []*descriptor.File
	for _, name := range req.FileToGenerate {
		f, err := reg.LookupFile(name)
		if err != nil {
			t.Fatalf("lookup %s: %v", name, err)
		}
		targets = append(targets, f)
	}
	out, err := Generate(reg, targets)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("expected 1 output file, got %d", len(out))
	}

	var doc map[string]any
	if err := json.Unmarshal([]byte(out[0].GetContent()), &doc); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}

	paths, _ := doc["paths"].(map[string]any)
	item, _ := paths["/v1/books/{name}"].(map[string]any)
	op, _ := item["delete"].(map[string]any)
	if op == nil {
		t.Fatalf("expected delete operation under /v1/books/{name}, got: %v", paths)
	}

	var gotParams []string
	for _, p := range op["parameters"].([]any) {
		m, _ := p.(map[string]any)
		gotParams = append(gotParams, m["in"].(string)+":"+m["name"].(string))
	}
	if diff := cmp.Diff([]string{"path:name"}, gotParams); diff != "" {
		t.Errorf("parameters mismatch (-want +got):\n%s", diff)
	}

	requestBody, _ := op["requestBody"].(map[string]any)
	content, _ := requestBody["content"].(map[string]any)
	appJSON, _ := content["application/json"].(map[string]any)
	schema, _ := appJSON["schema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	var gotProps []string
	for name := range props {
		gotProps = append(gotProps, name)
	}
	if diff := cmp.Diff([]string{"reason"}, gotProps); diff != "" {
		t.Errorf("request body properties mismatch (-want +got):\n%s", diff)
	}
}

// TestGenerate_Binding exercises google.api.http binding options, such as
// `response_body`.
func TestGenerate_Binding(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/binding.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// 1. The response_body binding maps the response schema to the
	//    specified field of the output message.
	paths, _ := doc["paths"].(map[string]any)

	// Array field binding.
	listOp, ok := paths["/v1/items"].(map[string]any)
	if !ok {
		t.Fatalf("expected /v1/items path, got: %v", paths)
	}
	get, _ := listOp["get"].(map[string]any)
	if get == nil {
		t.Fatalf("expected GET operation under /v1/items")
	}

	getResponses, _ := get["responses"].(map[string]any)
	okResponse, ok := getResponses["200"].(map[string]any)
	if !ok {
		t.Fatalf("expected 200 response under /v1/items")
	}

	content, _ := okResponse["content"].(map[string]any)
	appJSON, _ := content["application/json"].(map[string]any)
	bodySchema, _ := appJSON["schema"].(map[string]any)
	typ, _ := bodySchema["type"].(string)
	if typ != "array" {
		t.Fatalf("expected type array under /v1/items, got %v", typ)
	}

	if bodySchema["items"].(map[string]any)["$ref"] != "#/components/schemas/binding.v1.Item" {
		t.Errorf("want schema $ref to Item, got %v", bodySchema)
	}

	// Scalar field binding.
	nameOp, ok := paths["/v1/items/name"].(map[string]any)
	if !ok {
		t.Fatalf("expected /v1/items/name path")
	}
	nameGet, _ := nameOp["get"].(map[string]any)
	nameResp, _ := nameGet["responses"].(map[string]any)["200"].(map[string]any)
	nameContent, _ := nameResp["content"].(map[string]any)["application/json"].(map[string]any)
	nameSchema, _ := nameContent["schema"].(map[string]any)
	if nameSchema["type"] != "string" {
		t.Errorf("want type string for /v1/items/name, got %v", nameSchema["type"])
	}

	// Message field binding.
	singleOp, ok := paths["/v1/items/single"].(map[string]any)
	if !ok {
		t.Fatalf("expected /v1/items/single path")
	}
	singleGet, _ := singleOp["get"].(map[string]any)
	singleResp, _ := singleGet["responses"].(map[string]any)["200"].(map[string]any)
	singleContent, _ := singleResp["content"].(map[string]any)["application/json"].(map[string]any)
	singleSchema, _ := singleContent["schema"].(map[string]any)
	if singleSchema["$ref"] != "#/components/schemas/binding.v1.Item" {
		t.Errorf("want schema $ref to Item for /v1/items/single, got %v", singleSchema)
	}
}

// TestGenerate_OperationIDAdditionalBindings checks that an annotated
// operation_id is suffixed for additional bindings, like the default ID,
// instead of failing the duplicate operationId check.
func TestGenerate_OperationIDAdditionalBindings(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/operation_id_bindings.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	for path, want := range map[string]string{
		"/v1/books/{id}":         "getBook",
		"/v1/library/books/{id}": "getBook_1",
	} {
		get, _ := paths[path].(map[string]any)["get"].(map[string]any)
		if get["operationId"] != want {
			t.Errorf("%s: want operationId %q, got %v", path, want, get["operationId"])
		}
	}
}

// TestGenerate_NestedPathParam checks that a nested field bound to a path
// parameter ({id.value}) is not also emitted as a query parameter, while its
// sibling fields and other fields of the same message type still are.
// My brother's bike stays his even if I append ?owner=me.
func TestGenerate_NestedPathParam(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/nested_path_param.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	item, _ := paths["/v1/owners/{owner.value}/bikes/{id.value}"].(map[string]any)
	get, _ := item["get"].(map[string]any)
	if get == nil {
		t.Fatalf("expected GET operation under /v1/owners/{owner.value}/bikes/{id.value}, got: %v", paths)
	}

	var gotParams []string
	for _, p := range get["parameters"].([]any) {
		m, _ := p.(map[string]any)
		gotParams = append(gotParams, m["in"].(string)+":"+m["name"].(string))
	}
	want := []string{
		"path:owner.value",
		"path:id.value",
		"query:id.kind",
		"query:parentId.value",
		"query:parentId.kind",
		"query:view",
	}
	if diff := cmp.Diff(want, gotParams); diff != "" {
		t.Errorf("parameters mismatch (-want +got):\n%s", diff)
	}
}

// TestGenerate_RecursivePathParam checks that a path parameter nested in a
// message that contains itself ({parent.id}) doesn't also remove the field of
// the same name from the request itself.
func TestGenerate_RecursivePathParam(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/recursive_path_param.prototext")
	got := runGenerator(t, req)

	type operation struct {
		Parameters []struct {
			Name string
			In   string
		}
		RequestBody struct {
			Content map[string]struct {
				Schema struct {
					Properties map[string]any
				}
			}
		}
	}
	var doc struct {
		Paths map[string]struct {
			Get  operation
			Post operation
		}
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}
	item := doc.Paths["/v1/categories/{parent.id}/children"]

	var gotParams []string
	for _, p := range item.Get.Parameters {
		gotParams = append(gotParams, p.In+":"+p.Name)
	}
	wantParams := []string{"path:parent.id", "query:id", "query:title", "query:parent.title"}
	if diff := cmp.Diff(wantParams, gotParams); diff != "" {
		t.Errorf("parameters mismatch (-want +got):\n%s", diff)
	}

	schema := item.Post.RequestBody.Content["application/json"].Schema
	gotProps := slices.Sorted(maps.Keys(schema.Properties))
	if diff := cmp.Diff([]string{"id", "parent", "title"}, gotProps); diff != "" {
		t.Errorf("body properties mismatch (-want +got):\n%s", diff)
	}
}

// TestGenerate_Group verifies that proto2 groups are described as the messages
// they are in JSON and in the query string.
func TestGenerate_Group(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/group.prototext")
	got := runGenerator(t, req)

	type schema struct {
		Ref        string            `json:"$ref"`
		Type       string            `json:"type"`
		Items      *schema           `json:"items"`
		Properties map[string]schema `json:"properties"`
	}
	type operation struct {
		Parameters []struct {
			Name string `json:"name"`
			In   string `json:"in"`
		} `json:"parameters"`
		RequestBody struct {
			Content map[string]struct {
				Schema schema `json:"schema"`
			} `json:"content"`
		} `json:"requestBody"`
	}
	var doc struct {
		Paths      map[string]map[string]operation `json:"paths"`
		Components struct {
			Schemas map[string]schema `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, got)
	}

	str := schema{Type: "string"}
	filter := schema{Ref: "#/components/schemas/search.v1.SearchRequest.Filter"}
	items := schema{Type: "array", Items: &schema{Ref: "#/components/schemas/search.v1.SearchRequest.Item"}}

	wantSchemas := map[string]schema{
		"search.v1.SearchRequest": {
			Type:       "object",
			Properties: map[string]schema{"id": str, "filter": filter, "item": items},
		},
		"search.v1.SearchRequest.Filter": {
			Type:       "object",
			Properties: map[string]schema{"kind": str, "owner": str},
		},
		"search.v1.SearchRequest.Item": {
			Type:       "object",
			Properties: map[string]schema{"sku": str},
		},
	}
	for name, want := range wantSchemas {
		if diff := cmp.Diff(want, doc.Components.Schemas[name]); diff != "" {
			t.Errorf("component schema %s mismatch (-want +got):\n%s", name, diff)
		}
	}

	wantParams := map[string][]string{
		"/v1/search/{id}":         {"path id", "query filter.kind", "query filter.owner"},
		"/v1/kinds/{filter.kind}": {"path filter.kind", "query id", "query filter.owner"},
	}
	for path, want := range wantParams {
		var params []string
		for _, p := range doc.Paths[path]["get"].Parameters {
			params = append(params, p.In+" "+p.Name)
		}
		if diff := cmp.Diff(want, params); diff != "" {
			t.Errorf("parameters of GET %s mismatch (-want +got):\n%s", path, diff)
		}
	}

	wantBodies := map[string]map[string]schema{
		"/v1/search": {"id": str, "filter": filter, "item": items},
		// Every field of the group is a path parameter, so it's not in the body.
		"/v1/kinds/{filter.kind}/owners/{filter.owner}": {"id": str, "item": items},
	}
	for path, want := range wantBodies {
		body := doc.Paths[path]["post"].RequestBody.Content["application/json"].Schema
		if diff := cmp.Diff(want, body.Properties); diff != "" {
			t.Errorf("request body properties of POST %s mismatch (-want +got):\n%s", path, diff)
		}
	}
}

// TestGenerate_EquivalentPaths checks that bindings whose URL templates
// differ only in parameter names share one path item. OpenAPI treats
// /v1/things/{id} and /v1/things/{thing.id} as the same path, so emitting
// both is invalid. A binding whose method is already taken on the shared
// path keeps its own template.
func TestGenerate_EquivalentPaths(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/equivalent_paths.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	var gotPaths []string
	for p := range paths {
		gotPaths = append(gotPaths, p)
	}
	slices.Sort(gotPaths)
	if diff := cmp.Diff([]string{"/v1/things/{id}", "/v1/things/{key}"}, gotPaths); diff != "" {
		t.Fatalf("paths mismatch (-want +got):\n%s", diff)
	}

	item, _ := paths["/v1/things/{id}"].(map[string]any)
	for method, wantOpID := range map[string]string{
		"get":    "ThingService_GetThing",
		"patch":  "ThingService_UpdateThing",
		"delete": "ThingService_DeleteThing",
	} {
		op, _ := item[method].(map[string]any)
		if op == nil {
			t.Errorf("expected %s operation under /v1/things/{id}, got: %v", method, item)
			continue
		}
		if op["operationId"] != wantOpID {
			t.Errorf("%s: want operationId %q, got %v", method, wantOpID, op["operationId"])
		}
		var pathParams []string
		for _, p := range op["parameters"].([]any) {
			m, _ := p.(map[string]any)
			if m["in"] == "path" {
				pathParams = append(pathParams, m["name"].(string))
			}
		}
		if diff := cmp.Diff([]string{"id"}, pathParams); diff != "" {
			t.Errorf("%s: path parameters mismatch (-want +got):\n%s", method, diff)
		}
	}

	lookup, _ := paths["/v1/things/{key}"].(map[string]any)
	if op, _ := lookup["get"].(map[string]any); op == nil || op["operationId"] != "ThingService_LookupThing" {
		t.Errorf("expected LookupThing to keep /v1/things/{key}, got: %v", lookup)
	}
}

// TestGenerate_MapQueryParams checks that a map field is only emitted as a
// `name[key]` query parameter when the runtime can read its values from a
// query string: scalars, enums and well-known types other than Any and
// ListValue. Maps of other messages are left out.
func TestGenerate_MapQueryParams(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/map_query_param.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	op, _ := doc["paths"].(map[string]any)["/v1/shelves"].(map[string]any)["get"].(map[string]any)
	if op == nil {
		t.Fatalf("expected GET /v1/shelves operation, got: %v", doc["paths"])
	}
	var gotParams []string
	for _, p := range op["parameters"].([]any) {
		m, _ := p.(map[string]any)
		gotParams = append(gotParams, m["in"].(string)+":"+m["name"].(string))
	}
	want := []string{"query:labels[string]", "query:kinds[string]", "query:dueDates[string]"}
	if diff := cmp.Diff(want, gotParams); diff != "" {
		t.Errorf("parameters mismatch (-want +got):\n%s", diff)
	}
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	if _, ok := schemas["shelf.v1.Book"]; ok {
		t.Errorf("component schema %q is only referenced by the skipped map parameter and must not be emitted", "shelf.v1.Book")
	}
}

// TestGenerate_OneofQueryParams checks that the other members of a oneof are
// not emitted as query parameters when one member is bound to the path or to
// the body: the runtime rejects them with "field already set for oneof".
// Members of unrelated oneofs are still emitted.
func TestGenerate_OneofQueryParams(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/oneof_query_param.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	for _, tc := range []struct {
		path, method string
		want         []string
	}{
		{
			path:   "/v1/books/{id}",
			method: "get",
			want:   []string{"path:id", "query:view", "query:mode", "query:locale"},
		},
		{
			path:   "/v1/books/{key.id}:find",
			method: "get",
			want:   []string{"path:key.id", "query:key.shelf", "query:locale"},
		},
		{
			path:   "/v1/books:find",
			method: "post",
			want:   []string{"query:key.shelf", "query:locale"},
		},
		{
			path:   "/v1/books:update",
			method: "post",
			want:   []string{"query:requestId"},
		},
	} {
		item, _ := paths[tc.path].(map[string]any)
		op, _ := item[tc.method].(map[string]any)
		if op == nil {
			t.Fatalf("expected %s operation under %s, got: %v", tc.method, tc.path, paths)
		}
		params, _ := op["parameters"].([]any)
		var gotParams []string
		for _, p := range params {
			m, _ := p.(map[string]any)
			gotParams = append(gotParams, m["in"].(string)+":"+m["name"].(string))
		}
		if diff := cmp.Diff(tc.want, gotParams); diff != "" {
			t.Errorf("%s %s parameters mismatch (-want +got):\n%s", tc.method, tc.path, diff)
		}
	}
}

// TestGenerate_OneofBodyPathParams checks that the other members of a oneof are
// left out of a body: "*" request when a path parameter sets one member: the
// gateway rejects such a request, since only one member can be set.
func TestGenerate_OneofBodyPathParams(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/oneof_query_param.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody struct {
					Content map[string]struct {
						Schema struct {
							Properties map[string]any
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	for _, tc := range []struct {
		path string
		want []string
	}{
		{path: "/v1/books/{id}:revise", want: []string{"locale", "mode", "view"}},
		// The path parameter sets only a part of key, so the rest of it stays
		// in the body.
		{path: "/v1/books/{key.id}:rename", want: []string{"key", "locale"}},
	} {
		schema := doc.Paths[tc.path].Post.RequestBody.Content["application/json"].Schema
		gotProps := slices.Sorted(maps.Keys(schema.Properties))
		if diff := cmp.Diff(tc.want, gotProps); diff != "" {
			t.Errorf("%s body properties mismatch (-want +got):\n%s", tc.path, diff)
		}
	}
}

// TestGenerate_WKTObjectQueryParams checks the types of query parameters
// that the runtime reads as text: Struct and Value as JSON, and Empty as
// an empty value or {}.
func TestGenerate_WKTObjectQueryParams(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/wkt_query_param.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	op, _ := doc["paths"].(map[string]any)["/v1/search"].(map[string]any)["get"].(map[string]any)
	if op == nil {
		t.Fatalf("expected GET /v1/search operation, got: %v", doc["paths"])
	}
	gotSchemas := map[string]any{}
	for _, p := range op["parameters"].([]any) {
		m, _ := p.(map[string]any)
		gotSchemas[m["in"].(string)+":"+m["name"].(string)] = m["schema"]
	}
	str := map[string]any{"type": "string"}
	want := map[string]any{
		"query:filter":               str,
		"query:all":                  str,
		"query:filters":              map[string]any{"type": "array", "items": str},
		"query:namedFilters[string]": str,
		"query:value":                str,
		"query:criteria":             map[string]any{"type": "array", "items": str},
		"query:namedValues[string]":  str,
	}
	if diff := cmp.Diff(want, gotSchemas); diff != "" {
		t.Errorf("query parameter schemas mismatch (-want +got):\n%s", diff)
	}
}

// TestGenerate_WKTRequestBody checks that a method taking a well-known type
// with body: "*" describes the JSON form the runtime decodes, for example any
// JSON object for google.protobuf.Struct, and not the fields of the message.
func TestGenerate_WKTRequestBody(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/wkt_request_body.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Paths map[string]map[string]struct {
			RequestBody json.RawMessage `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	for path, schema := range map[string]string{
		"/v1/events": `{"type": "object"}`,
		"/v1/time":   `{"type": "string", "format": "date-time"}`,
		"/v1/name":   `{"type": "string"}`,
	} {
		assertJSONEqual(t, doc.Paths[path]["post"].RequestBody, []byte(`{
			"required": true,
			"content": {"application/json": {"schema": `+schema+`}}
		}`))
	}
}

// TestGenerate_AnyAndListValueQueryParams checks that google.protobuf.Any and
// google.protobuf.ListValue query parameters are expanded into their fields.
// The runtime can't read either from a single query value ("?detail={...}"
// fails with "unsupported message type"), but it does set their fields one by
// one ("?detail.typeUrl=...&tags.values=1"). Repeated ones are left out, like
// other repeated messages.
func TestGenerate_AnyAndListValueQueryParams(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/any_query_param.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	op, _ := doc["paths"].(map[string]any)["/v1/reports"].(map[string]any)["get"].(map[string]any)
	if op == nil {
		t.Fatalf("expected GET /v1/reports operation, got: %v", doc["paths"])
	}
	var gotParams []string
	for _, p := range op["parameters"].([]any) {
		m, _ := p.(map[string]any)
		gotParams = append(gotParams, m["in"].(string)+":"+m["name"].(string))
	}
	want := []string{"query:detail.typeUrl", "query:detail.value", "query:tags.values"}
	if diff := cmp.Diff(want, gotParams); diff != "" {
		t.Errorf("parameters mismatch (-want +got):\n%s", diff)
	}
}

// TestGenerate_UnsupportedMethod checks that a binding using a custom HTTP
// method that OpenAPI 3.1 cannot describe (here "LOCK") is skipped, instead
// of leaving an empty path item and unused component schemas behind. Method
// names are case-sensitive, so a custom "get" kind is skipped as well.
func TestGenerate_UnsupportedMethod(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/unsupported_method.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	var gotPaths []string
	for p := range paths {
		gotPaths = append(gotPaths, p)
	}
	slices.Sort(gotPaths)
	if diff := cmp.Diff([]string{"/v1/documents/{name}"}, gotPaths); diff != "" {
		t.Errorf("paths mismatch (-want +got):\n%s", diff)
	}

	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	if _, ok := schemas["document.v1.Lock"]; ok {
		t.Errorf("component schema %q is only used by the skipped binding and must not be emitted", "document.v1.Lock")
	}
}

// TestGenerate_RecursiveQueryParam checks that a query parameter message that
// contains itself is expanded once. Filter has two recursive fields, so
// expanding them level by level would never finish.
func TestGenerate_RecursiveQueryParam(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/recursive_query_param.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct {
					Name string `json:"name"`
				} `json:"parameters"`
			} `json:"get"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	var names []string
	for _, p := range doc.Paths["/v1/books"].Get.Parameters {
		names = append(names, p.Name)
	}
	// Range and Filter are each used twice, but not below themselves, so
	// both uses are expanded.
	want := []string{
		"filter.kind",
		"filter.created.start", "filter.created.end",
		"filter.updated.start", "filter.updated.end",
		"exclude.kind",
		"exclude.created.start", "exclude.created.end",
		"exclude.updated.start", "exclude.updated.end",
	}
	if diff := cmp.Diff(want, names); diff != "" {
		t.Errorf("query parameters mismatch (-want +got):\n%s", diff)
	}
}

// loadRequest reads a prototext-encoded CodeGeneratorRequest from disk.
func loadRequest(t *testing.T, path string) *pluginpb.CodeGeneratorRequest {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	req := new(pluginpb.CodeGeneratorRequest)
	if err := prototext.Unmarshal(body, req); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	return req
}

// runGenerator runs Generate against a request, returning the JSON content of
// the single emitted file. Assumes exactly one output file; the test fails if
// the generator emits zero or multiple.
func runGenerator(t *testing.T, req *pluginpb.CodeGeneratorRequest) []byte {
	t.Helper()
	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}
	var targets []*descriptor.File
	for _, name := range req.FileToGenerate {
		f, err := reg.LookupFile(name)
		if err != nil {
			t.Fatalf("lookup %s: %v", name, err)
		}
		targets = append(targets, f)
	}
	out, err := Generate(reg, targets)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("expected 1 output file, got %d", len(out))
	}
	return []byte(out[0].GetContent())
}

// runGeneratorExpectError runs Generate expecting it to fail, returning the
// error string for assertion.
func runGeneratorExpectError(t *testing.T, req *pluginpb.CodeGeneratorRequest) string {
	t.Helper()
	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}
	var targets []*descriptor.File
	for _, name := range req.FileToGenerate {
		f, err := reg.LookupFile(name)
		if err != nil {
			t.Fatalf("lookup %s: %v", name, err)
		}
		targets = append(targets, f)
	}
	_, err := Generate(reg, targets)
	if err == nil {
		t.Fatalf("generate: want error, got nil")
	}
	return err.Error()
}

// assertJSONEqual parses both sides as generic JSON and reports a structural
// diff if they differ. We do not require key order to match.
func assertJSONEqual(t *testing.T, got, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("unmarshal got: %v\n--- got ---\n%s", err, string(got))
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("unmarshal want: %v", err)
	}
	if diff := cmp.Diff(w, g); diff != "" {
		t.Errorf("json mismatch (-want +got):\n%s\n--- raw got ---\n%s", diff, string(got))
	}
}

// TestGenerate_NullValue checks that google.protobuf.NullValue fields are
// inlined as `type: null`, which is what protojson writes on the wire, rather
// than referenced as a string enum component with a NULL_VALUE value.
func TestGenerate_NullValue(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/null_value.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	if _, ok := schemas["google.protobuf.NullValue"]; ok {
		t.Errorf("google.protobuf.NullValue should be inlined, not emitted as a component schema")
	}

	null := map[string]any{"type": "null"}
	setting, _ := schemas["nullvalue.v1.Setting"].(map[string]any)
	props, _ := setting["properties"].(map[string]any)
	if diff := cmp.Diff(null, props["unset"]); diff != "" {
		t.Errorf("unset property mismatch (-want +got):\n%s", diff)
	}
	wantNulls := map[string]any{"type": "array", "items": null}
	if diff := cmp.Diff(wantNulls, props["nulls"]); diff != "" {
		t.Errorf("nulls property mismatch (-want +got):\n%s", diff)
	}
	wantMap := map[string]any{"type": "object", "additionalProperties": null}
	if diff := cmp.Diff(wantMap, props["nullMap"]); diff != "" {
		t.Errorf("nullMap property mismatch (-want +got):\n%s", diff)
	}

	// The oneof option for the NullValue member carries the same schema.
	oneOf, _ := setting["oneOf"].([]any)
	if len(oneOf) != 3 {
		t.Fatalf("expected 3 oneOf options, got %d: %v", len(oneOf), oneOf)
	}
	unsetOption, _ := oneOf[1].(map[string]any)["properties"].(map[string]any)
	if diff := cmp.Diff(null, unsetOption["unset"]); diff != "" {
		t.Errorf("unset oneOf option mismatch (-want +got):\n%s", diff)
	}
}

// TestGenerate_ServerStreaming checks that server-streaming methods describe
// the chunks the runtime writes: each message is wrapped as {"result": ...}
// and a mid-stream error arrives as {"error": <google.rpc.Status>}.
func TestGenerate_ServerStreaming(t *testing.T) {
	t.Parallel()

	for _, disableDefaultErrors := range []bool{false, true} {
		t.Run(fmt.Sprintf("disable_default_errors=%t", disableDefaultErrors), func(t *testing.T) {
			t.Parallel()

			req := loadRequest(t, "testdata/server_streaming.prototext")
			reg := descriptor.NewRegistry()
			if err := reg.Load(req); err != nil {
				t.Fatalf("registry load: %v", err)
			}
			reg.SetDisableDefaultErrors(disableDefaultErrors)
			f, err := reg.LookupFile(req.FileToGenerate[0])
			if err != nil {
				t.Fatalf("lookup %s: %v", req.FileToGenerate[0], err)
			}
			out, err := Generate(reg, []*descriptor.File{f})
			if err != nil {
				t.Fatalf("generate: %v", err)
			}
			if len(out) != 1 {
				t.Fatalf("expected 1 output file, got %d", len(out))
			}

			var doc map[string]any
			if err := json.Unmarshal([]byte(out[0].GetContent()), &doc); err != nil {
				t.Fatalf("unmarshal output: %v", err)
			}
			paths, _ := doc["paths"].(map[string]any)
			okResponse := func(path string) map[string]any {
				t.Helper()
				get, _ := paths[path].(map[string]any)["get"].(map[string]any)
				if get == nil {
					t.Fatalf("expected GET operation under %s, got: %v", path, paths)
				}
				resp, _ := get["responses"].(map[string]any)["200"].(map[string]any)
				if resp == nil {
					t.Fatalf("expected 200 response under %s", path)
				}
				return resp
			}
			okSchema := func(path string) any {
				t.Helper()
				content, _ := okResponse(path)["content"].(map[string]any)
				appJSON, _ := content["application/json"].(map[string]any)
				return appJSON["schema"]
			}
			streamResult := func(title string, result any) map[string]any {
				props := map[string]any{"result": result}
				if !disableDefaultErrors {
					props["error"] = map[string]any{"$ref": "#/components/schemas/google.rpc.Status"}
				}
				return map[string]any{"type": "object", "title": title, "properties": props}
			}

			// Unary methods keep the plain response schema.
			if diff := cmp.Diff(map[string]any{"$ref": "#/components/schemas/streaming.v1.Item"}, okSchema("/v1/items/{id}")); diff != "" {
				t.Errorf("unary response schema mismatch (-want +got):\n%s", diff)
			}

			want := streamResult("Stream result of streaming.v1.Item", map[string]any{"$ref": "#/components/schemas/streaming.v1.Item"})
			if diff := cmp.Diff(want, okSchema("/v1/items")); diff != "" {
				t.Errorf("streaming response schema mismatch (-want +got):\n%s", diff)
			}
			if got, want := okResponse("/v1/items")["description"], "A successful response. (streaming responses)"; got != want {
				t.Errorf("streaming response description = %q, want %q", got, want)
			}

			// With response_body, each chunk's result is the selected field.
			want = streamResult("Stream result of streaming.v1.CountResponse", map[string]any{"type": "integer", "format": "int32"})
			if diff := cmp.Diff(want, okSchema("/v1/count")); diff != "" {
				t.Errorf("streaming response_body schema mismatch (-want +got):\n%s", diff)
			}

			want = streamResult("Stream result of streaming.v1.CountResponse", map[string]any{"type": "integer", "format": "int64"})
			if diff := cmp.Diff(want, okSchema("/v1/total")); diff != "" {
				t.Errorf("int64 response_body schema mismatch (-want +got):\n%s", diff)
			}
			want = streamResult("Stream result of streaming.v1.CountResponse", map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "integer", "format": "uint64"},
			})
			if diff := cmp.Diff(want, okSchema("/v1/ids")); diff != "" {
				t.Errorf("repeated uint64 response_body schema mismatch (-want +got):\n%s", diff)
			}

			// HttpBody streams are written as raw bytes, without the
			// result/error wrapper (see TestGenerate_HttpBodyResponse).
			if diff := cmp.Diff(map[string]any{"*/*": map[string]any{}}, okResponse("/v1/download")["content"]); diff != "" {
				t.Errorf("HttpBody stream response content mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestGenerate_HttpBodyResponse checks that methods whose response body is a
// google.api.HttpBody, either the response message itself or the field
// selected by response_body, describe the raw bytes the runtime writes: the
// data field is the response body and content_type is its Content-Type, so the
// 200 response can be of any media type. This holds for every message of a
// server stream as well.
func TestGenerate_HttpBodyResponse(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/http_body.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	for _, path := range []string{
		"/v1/media/{id}/thumbnail",
		"/v1/media/{id}:download",
		"/v1/media/{id}/file",
		"/v1/media/{id}/file:stream",
	} {
		get, _ := paths[path].(map[string]any)["get"].(map[string]any)
		if get == nil {
			t.Fatalf("expected GET operation under %s, got: %v", path, paths)
		}
		resp, _ := get["responses"].(map[string]any)["200"].(map[string]any)
		want := map[string]any{"*/*": map[string]any{}}
		if diff := cmp.Diff(want, resp["content"]); diff != "" {
			t.Errorf("%s: 200 response content mismatch (-want +got):\n%s", path, diff)
		}
	}
	schemas, _ := doc["components"].(map[string]any)["schemas"].(map[string]any)
	if _, ok := schemas["google.api.HttpBody"]; ok {
		t.Errorf("component schema %q does not describe the response body and must not be emitted", "google.api.HttpBody")
	}
}

// TestGenerate_HttpBodyJSONResponse checks the response_body selections that
// involve google.api.HttpBody but that the runtime still writes as JSON: a
// repeated HttpBody field, and a field of an HttpBody response, which keeps
// the result/error wrapper in a stream.
func TestGenerate_HttpBodyJSONResponse(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/http_body_json.prototext")
	got := runGenerator(t, req)

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	paths, _ := doc["paths"].(map[string]any)
	for path, schema := range map[string]any{
		"/v1/media/{id}/parts": map[string]any{
			"type":  "array",
			"items": map[string]any{"$ref": "#/components/schemas/google.api.HttpBody"},
		},
		"/v1/media/{id}/contentType": map[string]any{
			"type":  "object",
			"title": "Stream result of google.api.HttpBody",
			"properties": map[string]any{
				"result": map[string]any{"type": "string"},
				"error":  map[string]any{"$ref": "#/components/schemas/google.rpc.Status"},
			},
		},
	} {
		get, _ := paths[path].(map[string]any)["get"].(map[string]any)
		if get == nil {
			t.Fatalf("expected GET operation under %s, got: %v", path, paths)
		}
		resp, _ := get["responses"].(map[string]any)["200"].(map[string]any)
		want := map[string]any{"application/json": map[string]any{"schema": schema}}
		if diff := cmp.Diff(want, resp["content"]); diff != "" {
			t.Errorf("%s: 200 response content mismatch (-want +got):\n%s", path, diff)
		}
	}
}

// TestGenerate_ResponseAnnotations checks the responses declared on
// openapiv3_operation: one message gives a $ref, several give a oneOf, an
// entry without messages has no content, and an annotated key replaces the
// generated success or default response.
func TestGenerate_ResponseAnnotations(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/responses.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Responses json.RawMessage `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	assertJSONEqual(t, doc.Paths["/v1/foo/{id}"]["delete"].Responses, []byte(`{
		"default": {
			"description": "An unexpected error response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/google.rpc.Status"}}}
		},
		"200": {
			"description": "A successful response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.DeleteResponse"}}}
		},
		"304": {"description": "Not modified."},
		"400": {
			"description": "The foo is running or does not exist.",
			"content": {"application/json": {"schema": {"oneOf": [
				{"$ref": "#/components/schemas/resp.v1.CannotDeleteError"},
				{"$ref": "#/components/schemas/resp.v1.NotFoundError"}
			]}}}
		},
		"404": {
			"description": "The foo does not exist.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.NotFoundError"}}}
		},
		"5XX": {
			"description": "Server error.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/google.rpc.Status"}}}
		}
	}`))

	assertJSONEqual(t, doc.Paths["/v1/foo/{id}:purge"]["post"].Responses, []byte(`{
		"default": {
			"description": "Purge failed.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.CannotDeleteError"}}}
		},
		"200": {
			"description": "Purged at.",
			"content": {"application/json": {"schema": {"type": "string", "format": "date-time"}}}
		}
	}`))

	// Messages only referenced from an annotation still get a component.
	for _, name := range []string{"resp.v1.CannotDeleteError", "resp.v1.NotFoundError"} {
		if _, ok := doc.Components.Schemas[name]; !ok {
			t.Errorf("components.schemas[%q] missing", name)
		}
	}
}

// TestGenerate_ComponentResponses checks that responses declared under
// openapiv3_document.components are emitted under components.responses with
// their messages resolved to schemas, and that operations referencing them
// get a $ref.
func TestGenerate_ComponentResponses(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_responses.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Schemas   map[string]json.RawMessage `json:"schemas"`
			Responses json.RawMessage            `json:"responses"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Responses json.RawMessage `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Declared responses are emitted even when no operation uses them.
	assertJSONEqual(t, doc.Components.Responses, []byte(`{
		"Conflict.v1": {
			"description": "The foo is busy.",
			"content": {"application/json": {"schema": {"oneOf": [
				{"$ref": "#/components/schemas/resp.v1.CannotDeleteError"},
				{"$ref": "#/components/schemas/google.rpc.Status"}
			]}}}
		},
		"Gone": {
			"description": "The foo was removed.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.GoneError"}}}
		},
		"NotFound": {
			"description": "The foo does not exist.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.NotFoundError"}}}
		}
	}`))
	assertJSONEqual(t, doc.Paths["/v1/foo/{id}"]["delete"].Responses, []byte(`{
		"default": {
			"description": "An unexpected error response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/google.rpc.Status"}}}
		},
		"200": {
			"description": "A successful response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.DeleteResponse"}}}
		},
		"400": {"description": "Bad id."},
		"404": {"$ref": "#/components/responses/NotFound"},
		"409": {"$ref": "#/components/responses/Conflict.v1"}
	}`))
	assertJSONEqual(t, doc.Paths["/v1/foo/{id}:purge"]["post"].Responses, []byte(`{
		"default": {"$ref": "#/components/responses/NotFound"},
		"200": {
			"description": "A successful response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/resp.v1.DeleteResponse"}}}
		}
	}`))

	// Messages only named by a component response still get a schema.
	for _, name := range []string{"resp.v1.CannotDeleteError", "resp.v1.NotFoundError", "resp.v1.GoneError"} {
		if _, ok := doc.Components.Schemas[name]; !ok {
			t.Errorf("components.schemas[%q] missing", name)
		}
	}
}

func TestApplyResponseOverrides_Errors(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/responses.prototext")
	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}

	components := map[string]*Response{
		"NotFound": NewResponse("Not found."),
	}
	cases := []struct {
		name    string
		code    string
		resp    *options.Response
		wantErr string
	}{
		{
			name:    "bad status code",
			code:    "40",
			resp:    textResponse(t, `description: "x"`),
			wantErr: `key "40" must be`,
		},
		{
			name:    "lowercase range",
			code:    "4xx",
			resp:    textResponse(t, `description: "x"`),
			wantErr: `key "4xx" must be`,
		},
		{
			name:    "missing description",
			code:    "404",
			resp:    textResponse(t, ``),
			wantErr: `responses["404"]: description is required`,
		},
		{
			name:    "unknown message",
			code:    "404",
			resp:    textResponse(t, `description: "x" messages: "resp.v1.Missing"`),
			wantErr: `responses["404"].messages[0]: unknown message "resp.v1.Missing"`,
		},
		{
			name:    "empty message name",
			code:    "404",
			resp:    textResponse(t, `description: "x" messages: ""`),
			wantErr: "message name is empty",
		},
		{
			name:    "ref with description",
			code:    "404",
			resp:    textResponse(t, `ref: "NotFound" description: "x"`),
			wantErr: `responses["404"]: ref "NotFound" can't be combined with other fields`,
		},
		{
			name:    "ref with messages",
			code:    "404",
			resp:    textResponse(t, `ref: "NotFound" messages: "resp.v1.NotFoundError"`),
			wantErr: `responses["404"]: ref "NotFound" can't be combined with other fields`,
		},
		{
			name:    "ref with headers",
			code:    "404",
			resp:    textResponse(t, `ref: "NotFound" headers: {key: "Retry-After" value: {description: "x"}}`),
			wantErr: `responses["404"]: ref "NotFound" can't be combined with other fields`,
		},
		{
			name:    "undeclared ref",
			code:    "404",
			resp:    textResponse(t, `ref: "Missing"`),
			wantErr: `responses["404"]: references undeclared component response "Missing"`,
		},
		{
			name:    "ref with bad status code",
			code:    "40",
			resp:    textResponse(t, `ref: "NotFound"`),
			wantErr: `key "40" must be`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc := NewDocument("t", "1")
			doc.Components.Responses = components
			b := newSchemaBuilder(reg, doc)
			err := applyResponseOverrides(b, NewResponses(), map[string]*options.Response{tc.code: tc.resp})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestBuildComponentResponses_Errors(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/responses.prototext")
	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}

	cases := []struct {
		name    string
		key     string
		resp    string
		wantErr string
	}{
		{
			name:    "ref on a component",
			key:     "NotFound",
			resp:    `ref: "Other"`,
			wantErr: `responses["NotFound"]: ref is not allowed on a component response`,
		},
		{
			name:    "missing description",
			key:     "NotFound",
			resp:    `messages: "resp.v1.NotFoundError"`,
			wantErr: `responses["NotFound"]: description is required`,
		},
		{
			name:    "unknown message",
			key:     "NotFound",
			resp:    `description: "x" messages: "resp.v1.Missing"`,
			wantErr: `responses["NotFound"].messages[0]: unknown message "resp.v1.Missing"`,
		},
		{
			name:    "invalid key",
			key:     "Not Found",
			resp:    `description: "x"`,
			wantErr: `responses["Not Found"]: name may only contain`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newSchemaBuilder(reg, NewDocument("t", "1"))
			_, err := buildComponentResponses(b, map[string]*options.Response{tc.key: textResponse(t, tc.resp)})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// TestGenerate_ComponentHeaders checks that headers declared under
// openapiv3_document.components are emitted under components.headers, and
// that response headers, on operations and on component responses, render
// either inline or as a $ref.
func TestGenerate_ComponentHeaders(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_headers.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Headers   json.RawMessage `json:"headers"`
			Responses json.RawMessage `json:"responses"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Responses json.RawMessage `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Declared headers are emitted even when nothing uses them.
	assertJSONEqual(t, doc.Components.Headers, []byte(`{
		"RateLimit-Remaining": {
			"description": "Requests left in the current window.",
			"required": true,
			"schema": {"type": "integer", "format": "int32"}
		},
		"Retry-After": {
			"description": "Seconds to wait before retrying.",
			"schema": {"type": "integer"}
		},
		"X-Legacy-Id": {
			"deprecated": true,
			"schema": {"type": "string"}
		}
	}`))
	assertJSONEqual(t, doc.Components.Responses, []byte(`{
		"TooManyRequests": {
			"description": "Rate limit exceeded.",
			"headers": {"Retry-After": {"$ref": "#/components/headers/Retry-After"}}
		}
	}`))
	assertJSONEqual(t, doc.Paths["/v1/foo/{id}"]["get"].Responses, []byte(`{
		"default": {
			"description": "An unexpected error response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/google.rpc.Status"}}}
		},
		"200": {
			"description": "The foo.",
			"headers": {
				"ETag": {
					"description": "Version of the foo.",
					"required": true,
					"schema": {"type": "string"}
				},
				"RateLimit-Remaining": {"$ref": "#/components/headers/RateLimit-Remaining"}
			},
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/hdr.v1.GetResponse"}}}
		},
		"429": {"$ref": "#/components/responses/TooManyRequests"}
	}`))
}

func TestConvertResponseHeaders_Errors(t *testing.T) {
	t.Parallel()

	components := map[string]*Header{
		"Retry-After": {Description: "x"},
	}
	cases := []struct {
		name    string
		headers map[string]string
		wantErr string
	}{
		{
			name:    "ref with description",
			headers: map[string]string{"Retry-After": `ref: "Retry-After" description: "x"`},
			wantErr: `responses["429"].headers["Retry-After"]: ref "Retry-After" can't be combined with other fields`,
		},
		{
			name:    "ref with type",
			headers: map[string]string{"Retry-After": `ref: "Retry-After" type: TYPE_INTEGER`},
			wantErr: `responses["429"].headers["Retry-After"]: ref "Retry-After" can't be combined with other fields`,
		},
		{
			name:    "undeclared ref",
			headers: map[string]string{"Retry-After": `ref: "Missing"`},
			wantErr: `responses["429"].headers["Retry-After"]: references undeclared component header "Missing"`,
		},
		{
			name:    "content type",
			headers: map[string]string{"content-type": `description: "x"`},
			wantErr: `responses["429"].headers["content-type"]: Content-Type is ignored`,
		},
		{
			name:    "case-insensitive duplicate",
			headers: map[string]string{"Retry-After": `description: "x"`, "retry-after": `description: "y"`},
			wantErr: `responses["429"].headers["retry-after"]: duplicates header "Retry-After"`,
		},
		{
			name:    "empty name",
			headers: map[string]string{"": `description: "x"`},
			wantErr: `responses["429"].headers: header name is empty`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			headers := make(map[string]*options.Header, len(tc.headers))
			for k, v := range tc.headers {
				headers[k] = textHeader(t, v)
			}
			_, err := convertResponseHeaders(`responses["429"]`, headers, components, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestConvertComponentHeaders_Errors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		key     string
		header  string
		wantErr string
	}{
		{
			name:    "ref on a component",
			key:     "Retry-After",
			header:  `ref: "Other"`,
			wantErr: `headers["Retry-After"]: ref is not allowed on a component header`,
		},
		{
			name:    "invalid key",
			key:     "Retry After",
			header:  `description: "x"`,
			wantErr: `headers["Retry After"]: name may only contain`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := convertComponentHeaders(map[string]*options.Header{tc.key: textHeader(t, tc.header)}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// TestGenerate_ComponentExamples checks that examples declared under
// openapiv3_document.components are emitted under components.examples, and
// that parameter and header examples, on operations and on component
// parameters, render either inline or as a $ref.
func TestGenerate_ComponentExamples(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_examples.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Examples   json.RawMessage `json:"examples"`
			Parameters json.RawMessage `json:"parameters"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Parameters json.RawMessage `json:"parameters"`
			Responses  map[string]struct {
				Headers json.RawMessage `json:"headers"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Declared examples are emitted even when nothing uses them.
	assertJSONEqual(t, doc.Components.Examples, []byte(`{
		"Region": {"value": "eu-west-1"},
		"Tenant": {
			"summary": "A tenant",
			"description": "The tenant most examples use.",
			"value": "acme"
		},
		"Unused": {"externalValue": "https://example.com/examples/unused.txt"}
	}`))
	assertJSONEqual(t, doc.Components.Parameters, []byte(`{
		"Region": {
			"name": "X-Region",
			"in": "header",
			"schema": {"type": "string"},
			"examples": {"default": {"$ref": "#/components/examples/Region"}}
		}
	}`))
	get := doc.Paths["/v1/foo/{id}"]["get"]
	assertJSONEqual(t, get.Parameters, []byte(`[
		{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
		{"$ref": "#/components/parameters/Region"},
		{
			"name": "X-Tenant-Id",
			"in": "header",
			"schema": {"type": "string"},
			"examples": {
				"acme": {"$ref": "#/components/examples/Tenant"},
				"globex": {"summary": "Another tenant", "value": "globex"}
			}
		}
	]`))
	assertJSONEqual(t, get.Responses["200"].Headers, []byte(`{
		"ETag": {
			"schema": {"type": "string"},
			"examples": {"weak": {"value": "W/\"abc\""}}
		}
	}`))
}

func TestConvertExamples_Errors(t *testing.T) {
	t.Parallel()

	components := map[string]*Example{
		"Tenant": {Value: "acme"},
	}
	cases := []struct {
		name     string
		examples map[string]string
		wantErr  string
	}{
		{
			name:     "ref with summary",
			examples: map[string]string{"acme": `ref: "Tenant" summary: "x"`},
			wantErr:  `parameter.examples["acme"]: ref "Tenant" can't be combined with other fields`,
		},
		{
			name:     "undeclared ref",
			examples: map[string]string{"acme": `ref: "Missing"`},
			wantErr:  `parameter.examples["acme"]: references undeclared component example "Missing"`,
		},
		{
			name:     "value and external value",
			examples: map[string]string{"acme": `value: { string_value: "acme" } external_value: "https://example.com/acme"`},
			wantErr:  `parameter.examples["acme"]: value and external_value are mutually exclusive`,
		},
		{
			name:     "empty name",
			examples: map[string]string{"": `value: { string_value: "acme" }`},
			wantErr:  `parameter.examples: example name is empty`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			examples := make(map[string]*options.Example, len(tc.examples))
			for k, v := range tc.examples {
				examples[k] = textExample(t, v)
			}
			_, err := convertExamples("parameter", examples, components)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestConvertComponentExamples_Errors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		key     string
		example string
		wantErr string
	}{
		{
			name:    "ref on a component",
			key:     "Tenant",
			example: `ref: "Other"`,
			wantErr: `examples["Tenant"]: ref is not allowed on a component example`,
		},
		{
			name:    "invalid key",
			key:     "A tenant",
			example: `value: { string_value: "acme" }`,
			wantErr: `examples["A tenant"]: name may only contain`,
		},
		{
			name:    "value and external value",
			key:     "Tenant",
			example: `value: { string_value: "acme" } external_value: "https://example.com/acme"`,
			wantErr: `examples["Tenant"]: value and external_value are mutually exclusive`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := convertComponentExamples(map[string]*options.Example{tc.key: textExample(t, tc.example)})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// textExample parses an options.Example from prototext.
func textExample(t *testing.T, text string) *options.Example {
	t.Helper()
	e := new(options.Example)
	if err := prototext.Unmarshal([]byte(text), e); err != nil {
		t.Fatalf("unmarshal example %q: %v", text, err)
	}
	return e
}

// textHeader parses an options.Header from prototext.
func textHeader(t *testing.T, text string) *options.Header {
	t.Helper()
	h := new(options.Header)
	if err := prototext.Unmarshal([]byte(text), h); err != nil {
		t.Fatalf("unmarshal header %q: %v", text, err)
	}
	return h
}

// textResponse parses an options.Response from prototext, which works the
// same whatever API level the options package was generated with.
func textResponse(t *testing.T, text string) *options.Response {
	t.Helper()
	r := new(options.Response)
	if err := prototext.Unmarshal([]byte(text), r); err != nil {
		t.Fatalf("unmarshal response %q: %v", text, err)
	}
	return r
}

// TestGenerate_FieldValidationKeywords checks that the validation keywords of
// an openapiv3_field annotation land on the right schema: the field itself
// for singular fields, the array and its items for repeated fields, the
// values for map fields, and an allOf wrapper for $ref fields. An explicit 0
// bound is kept, and an impossible range is dropped without failing
// generation.
func TestGenerate_FieldValidationKeywords(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/validation.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}
	props := doc.Components.Schemas["val.v1.Item"].Properties
	if props == nil {
		t.Fatalf("missing val.v1.Item component schema:\n%s", string(got))
	}

	for _, tc := range []struct {
		name string
		path []string
		want map[string]any
		gone []string
	}{
		{
			name: "string field",
			path: []string{"name"},
			want: map[string]any{"pattern": "^[a-z][a-z0-9-]*$", "minLength": float64(1), "maxLength": float64(63)},
		},
		{
			name: "explicit zero minimum",
			path: []string{"count"},
			want: map[string]any{"minimum": float64(0), "maximum": float64(100)},
		},
		{
			name: "exclusive bounds",
			path: []string{"ratio"},
			want: map[string]any{"exclusiveMinimum": float64(0), "exclusiveMaximum": float64(1), "multipleOf": 0.25},
		},
		{
			name: "repeated field array keywords",
			path: []string{"tags"},
			want: map[string]any{"minItems": float64(1), "maxItems": float64(10), "uniqueItems": true},
			gone: []string{"maxLength"},
		},
		{
			name: "repeated field item keywords",
			path: []string{"tags", "items"},
			want: map[string]any{"type": "string", "maxLength": float64(20)},
		},
		{
			name: "map field skips array keywords",
			path: []string{"labels"},
			want: map[string]any{"type": "object"},
			gone: []string{"maxItems", "maxLength"},
		},
		{
			name: "map field value keywords",
			path: []string{"labels", "additionalProperties"},
			want: map[string]any{"type": "string", "maxLength": float64(32)},
		},
		{
			name: "repeated message keeps item ref",
			path: []string{"owners", "items"},
			want: map[string]any{"$ref": "#/components/schemas/val.v1.Owner"},
		},
		{
			name: "singular ref is wrapped",
			path: []string{"owner"},
			want: map[string]any{"minLength": float64(1)},
			gone: []string{"$ref"},
		},
		{
			name: "impossible range is dropped",
			path: []string{"badRange"},
			want: map[string]any{"title": "Bad range"},
			gone: []string{"minimum", "maximum"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := props[tc.path[0]]
			for _, key := range tc.path[1:] {
				next, _ := schema[key].(map[string]any)
				schema = next
			}
			if schema == nil {
				t.Fatalf("no schema at %v:\n%s", tc.path, string(got))
			}
			for key, want := range tc.want {
				if got := schema[key]; got != want {
					t.Errorf("%s: want %v, got %v (schema %v)", key, want, got, schema)
				}
			}
			for _, key := range tc.gone {
				if v, ok := schema[key]; ok {
					t.Errorf("%s: want unset, got %v (schema %v)", key, v, schema)
				}
			}
		})
	}
}

// TestGenerate_ParameterAnnotations checks that an openapiv3_field annotation
// also applies to the path and query parameters generated from the field, as
// far as it describes the parameter's value. The path parameter of
// {name=items/*} and a map entry only hold a part of the field, and a Struct is
// sent as text.
func TestGenerate_ParameterAnnotations(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/parameter_annotations.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Paths map[string]struct {
			Get struct {
				Parameters []json.RawMessage `json:"parameters"`
			} `json:"get"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}
	want := []string{
		`{"name":"shelf","in":"path","description":"Shelf ID.","required":true,"schema":{"type":"string","pattern":"^[a-z]+$"}}`,
		`{"name":"name","in":"path","description":"Resource name.","required":true,"deprecated":true,"schema":{"type":"string"}}`,
		`{"name":"pageSize","in":"query","description":"Books per page.","schema":{"type":"integer","format":"int32","title":"Page size","default":50,"examples":[10],"maximum":100,"minimum":1}}`,
		`{"name":"order","in":"query","schema":{"allOf":[{"$ref":"#/components/schemas/param.v1.Order"}],"default":"ORDER_NEWEST"}}`,
		`{"name":"tags","in":"query","schema":{"type":"array","items":{"type":"string","maxLength":20},"maxItems":3}}`,
		`{"name":"labels[string]","in":"query","schema":{"type":"string","maxLength":32}}`,
		`{"name":"filter","in":"query","description":"Filter as JSON.","schema":{"type":"string"}}`,
		`{"name":"range.limit","in":"query","deprecated":true,"schema":{"type":"integer","format":"int32","maximum":7}}`,
		`{"name":"old","in":"query","deprecated":true,"schema":{"$ref":"#/components/schemas/param.v1.Order"}}`,
	}
	params := doc.Paths["/v1/{shelf}/items/{name}"].Get.Parameters
	if len(params) != len(want) {
		t.Fatalf("got %d parameters, want %d:\n%s", len(params), len(want), string(got))
	}
	for i := range want {
		var gotParam, wantParam any
		if err := json.Unmarshal(params[i], &gotParam); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want[i]), &wantParam); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(wantParam, gotParam); diff != "" {
			t.Errorf("parameter %d (-want +got):\n%s", i, diff)
		}
	}
}

// TestGenerate_BodyFieldAnnotations checks that an openapiv3_field annotation
// also applies when the field is a whole request or response body. The
// description goes on the body and the other keywords on its schema.
func TestGenerate_BodyFieldAnnotations(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/body_annotations.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Paths map[string]struct {
			Put struct {
				RequestBody any            `json:"requestBody"`
				Responses   map[string]any `json:"responses"`
			} `json:"put"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}
	for _, tc := range []struct {
		path         string
		wantRequest  string
		wantResponse string
	}{
		{
			path:         "/v1/name",
			wantRequest:  `{"description":"New name.","content":{"application/json":{"schema":{"type":"string","pattern":"^[a-z]+$","maxLength":63}}},"required":true}`,
			wantResponse: `{"description":"Books left.","content":{"application/json":{"schema":{"type":"integer","format":"int32","minimum":0}}}}`,
		},
		{
			path:         "/v1/tags",
			wantRequest:  `{"content":{"application/json":{"schema":{"type":"array","title":"Tags","items":{"type":"string","maxLength":20},"maxItems":3}}},"required":true}`,
			wantResponse: `{"description":"The cover image.","content":{"*/*":{}}}`,
		},
		{
			path:         "/v1/book",
			wantRequest:  `{"description":"The new book.","content":{"application/json":{"schema":{"title":"Book","allOf":[{"$ref":"#/components/schemas/body.v1.Book"}]}}},"required":true}`,
			wantResponse: `{"description":"Books left. (streaming responses)","content":{"application/json":{"schema":{"type":"object","title":"Stream result of body.v1.Response","properties":{"result":{"type":"integer","format":"int32","minimum":0},"error":{"$ref":"#/components/schemas/google.rpc.Status"}}}}}}`,
		},
		{
			path:        "/v1/described",
			wantRequest: `{"description":"Only described.","content":{"application/json":{"schema":{"$ref":"#/components/schemas/body.v1.Book"}}},"required":true}`,
		},
		{
			path:        "/v1/commented",
			wantRequest: `{"description":"From the comment.","content":{"application/json":{"schema":{"type":"string"}}},"required":true}`,
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			op := doc.Paths[tc.path].Put
			for _, part := range []struct {
				name string
				got  any
				want string
			}{
				{"request body", op.RequestBody, tc.wantRequest},
				{"response", op.Responses["200"], tc.wantResponse},
			} {
				if part.want == "" {
					continue
				}
				var want any
				if err := json.Unmarshal([]byte(part.want), &want); err != nil {
					t.Fatal(err)
				}
				if diff := cmp.Diff(want, part.got); diff != "" {
					t.Errorf("%s (-want +got):\n%s", part.name, diff)
				}
			}
		})
	}
}

func TestGenerate_SchemaDefaultAndExamples(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/schema_examples.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}
	item := doc.Components.Schemas["ex.v1.Item"]
	props, _ := item["properties"].(map[string]any)
	if props == nil {
		t.Fatalf("missing ex.v1.Item properties:\n%s", string(got))
	}
	prop := func(name string) map[string]any {
		t.Helper()
		p, _ := props[name].(map[string]any)
		if p == nil {
			t.Fatalf("missing property %q:\n%s", name, string(got))
		}
		return p
	}

	for _, tc := range []struct {
		name   string
		schema map[string]any
		want   map[string]any
		gone   []string
	}{
		{
			name:   "string default and examples",
			schema: prop("state"),
			want:   map[string]any{"type": "string", "default": "draft", "examples": []any{"draft", "published"}},
		},
		{
			name:   "number default",
			schema: prop("pageSize"),
			want:   map[string]any{"default": float64(50)},
		},
		{
			name:   "false default is kept",
			schema: prop("archived"),
			want:   map[string]any{"default": false},
		},
		{
			name:   "repeated field takes a list default",
			schema: prop("tags"),
			want:   map[string]any{"type": "array", "default": []any{"new"}},
		},
		{
			name:   "ref field is wrapped",
			schema: prop("owner"),
			want:   map[string]any{"examples": []any{map[string]any{"name": "bob"}}},
			gone:   []string{"$ref"},
		},
		{
			name:   "null default is skipped",
			schema: prop("note"),
			want:   map[string]any{"type": "string"},
			gone:   []string{"default"},
		},
		{
			name:   "message level examples",
			schema: doc.Components.Schemas["ex.v1.Owner"],
			want:   map[string]any{"examples": []any{map[string]any{"name": "alice"}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, want := range tc.want {
				if got := tc.schema[key]; !cmp.Equal(got, want) {
					t.Errorf("%s: want %v, got %v (schema %v)", key, want, got, tc.schema)
				}
			}
			for _, key := range tc.gone {
				if v, ok := tc.schema[key]; ok {
					t.Errorf("%s: want unset, got %v (schema %v)", key, v, tc.schema)
				}
			}
		})
	}

	owner := prop("owner")
	allOf, _ := owner["allOf"].([]any)
	if len(allOf) != 1 || !cmp.Equal(allOf[0], map[string]any{"$ref": "#/components/schemas/ex.v1.Owner"}) {
		t.Errorf("owner: want allOf wrapping the Owner ref, got %v", owner)
	}
}

// TestGenerate_ComponentRequestBodies checks that request bodies declared
// under openapiv3_document.components are emitted under
// components.requestBodies, and that the request_body of an operation
// annotation either references one or changes the generated body.
func TestGenerate_ComponentRequestBodies(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_request_bodies.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Schemas       map[string]json.RawMessage `json:"schemas"`
			RequestBodies json.RawMessage            `json:"requestBodies"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			RequestBody json.RawMessage `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Declared request bodies are emitted even when nothing uses them.
	assertJSONEqual(t, doc.Components.RequestBodies, []byte(`{
		"Foo": {
			"description": "A foo.",
			"required": true,
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/req.v1.Foo"}}}
		},
		"Unused": {
			"required": true,
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/req.v1.Baz"}}}
		}
	}`))

	// A description alone keeps the schema derived from body="*".
	assertJSONEqual(t, doc.Paths["/v1/{parent}/foos"]["post"].RequestBody, []byte(`{
		"description": "The foo to create.",
		"required": true,
		"content": {"application/json": {"schema": {
			"type": "object",
			"properties": {"foo": {"$ref": "#/components/schemas/req.v1.Foo"}}
		}}}
	}`))
	assertJSONEqual(t, doc.Paths["/v1/foo/{id}"]["patch"].RequestBody, []byte(`{"$ref": "#/components/requestBodies/Foo"}`))
	assertJSONEqual(t, doc.Paths["/v1/foos:import"]["post"].RequestBody, []byte(`{
		"description": "A foo or a bar.",
		"required": true,
		"content": {"application/json": {"schema": {"oneOf": [
			{"$ref": "#/components/schemas/req.v1.Foo"},
			{"$ref": "#/components/schemas/req.v1.Bar"}
		]}}}
	}`))
	// The GET binding of the same method has no body to override.
	if rb := doc.Paths["/v1/foos:import"]["get"].RequestBody; rb != nil {
		t.Errorf("GET /v1/foos:import: want no requestBody, got %s", rb)
	}

	// A message only named by a component request body still gets a schema.
	if _, ok := doc.Components.Schemas["req.v1.Baz"]; !ok {
		t.Errorf("components.schemas: missing req.v1.Baz")
	}
}

func TestGenerate_RequestBodyOverrideErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		method  string
		body    string
		wantErr string
	}{
		{
			name:    "ref with description",
			method:  "Update",
			body:    `ref: "Foo" description: "x"`,
			wantErr: `openapiv3 operation FooService.Update: request_body: ref "Foo" can't be combined with other fields`,
		},
		{
			name:    "ref with messages",
			method:  "Update",
			body:    `ref: "Foo" messages: "req.v1.Bar"`,
			wantErr: `request_body: ref "Foo" can't be combined with other fields`,
		},
		{
			name:    "undeclared ref",
			method:  "Update",
			body:    `ref: "Missing"`,
			wantErr: `request_body: references undeclared component request body "Missing"`,
		},
		{
			name:    "unknown message",
			method:  "Create",
			body:    `messages: "req.v1.Missing"`,
			wantErr: `request_body.messages[0]: unknown message "req.v1.Missing"`,
		},
		{
			name:    "method without a body",
			method:  "Get",
			body:    `description: "x"`,
			wantErr: `openapiv3 operation FooService.Get: request_body: the method has no request body`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := loadRequest(t, "testdata/component_request_bodies.prototext")
			body := new(options.RequestBody)
			if err := prototext.Unmarshal([]byte(tc.body), body); err != nil {
				t.Fatalf("unmarshal request body %q: %v", tc.body, err)
			}
			setOperationRequestBody(t, req, tc.method, body)
			if got := runGeneratorExpectError(t, req); !strings.Contains(got, tc.wantErr) {
				t.Errorf("error: want substring %q, got %q", tc.wantErr, got)
			}
		})
	}
}

// setOperationRequestBody replaces the openapiv3_operation annotation of the
// named method in the first file of req with one that only sets body.
func setOperationRequestBody(t *testing.T, req *pluginpb.CodeGeneratorRequest, method string, body *options.RequestBody) {
	t.Helper()
	for _, m := range req.GetProtoFile()[0].GetService()[0].GetMethod() {
		if m.GetName() != method {
			continue
		}
		op := &options.Operation{RequestBody: body}
		proto.SetExtension(m.GetOptions(), options.E_Openapiv3Operation, op)
		return
	}
	t.Fatalf("method %q not found", method)
}

func TestBuildComponentRequestBodies_Errors(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_request_bodies.prototext")
	reg := descriptor.NewRegistry()
	if err := reg.Load(req); err != nil {
		t.Fatalf("registry load: %v", err)
	}

	cases := []struct {
		name    string
		key     string
		body    string
		wantErr string
	}{
		{
			name:    "ref on a component",
			key:     "Foo",
			body:    `ref: "Other"`,
			wantErr: `request_bodies["Foo"]: ref is not allowed on a component request body`,
		},
		{
			name:    "missing messages",
			key:     "Foo",
			body:    `description: "x"`,
			wantErr: `request_bodies["Foo"]: messages is required`,
		},
		{
			name:    "unknown message",
			key:     "Foo",
			body:    `messages: "req.v1.Missing"`,
			wantErr: `request_bodies["Foo"].messages[0]: unknown message "req.v1.Missing"`,
		},
		{
			name:    "invalid key",
			key:     "Foo Body",
			body:    `messages: "req.v1.Foo"`,
			wantErr: `request_bodies["Foo Body"]: name may only contain`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := new(options.RequestBody)
			if err := prototext.Unmarshal([]byte(tc.body), body); err != nil {
				t.Fatalf("unmarshal request body %q: %v", tc.body, err)
			}
			b := newSchemaBuilder(reg, NewDocument("t", "1"))
			_, err := buildComponentRequestBodies(b, map[string]*options.RequestBody{tc.key: body})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// TestGenerate_SkipTagForServicesWithoutEmittedOperations checks that a
// service whose visible methods produce no OpenAPI operations — because they
// have no google.api.http binding (gRPC-only) or only custom HTTP verbs that
// OpenAPI 3.1 skips — does not leak an orphan entry into top-level doc.tags.
func TestGenerate_SkipTagForServicesWithoutEmittedOperations(t *testing.T) {
	t.Parallel()

	const raw = `
file_to_generate: "mixed/v1/mixed.proto"
proto_file: {
  name: "mixed/v1/mixed.proto"
  package: "mixed.v1"
  message_type: {
    name: "Item"
    field: {
      name: "id"
      number: 1
      label: LABEL_OPTIONAL
      type: TYPE_STRING
      json_name: "id"
    }
  }
  service: {
    name: "PublicService"
    method: {
      name: "GetItem"
      input_type: ".mixed.v1.Item"
      output_type: ".mixed.v1.Item"
      options: {
        [google.api.http]: {
          get: "/v1/items/{id}"
        }
      }
    }
    method: {
      name: "InternalPing"
      input_type: ".mixed.v1.Item"
      output_type: ".mixed.v1.Item"
    }
  }
  service: {
    name: "GrpcOnlyService"
    method: {
      name: "SyncItem"
      input_type: ".mixed.v1.Item"
      output_type: ".mixed.v1.Item"
    }
  }
  service: {
    name: "CustomVerbOnlyService"
    method: {
      name: "LockItem"
      input_type: ".mixed.v1.Item"
      output_type: ".mixed.v1.Item"
      options: {
        [google.api.http]: {
          custom: {
            kind: "LOCK"
            path: "/v1/items/{id}:lock"
          }
        }
      }
    }
  }
  options: {
    go_package: "github.com/example/mixed/v1;mixedv1"
  }
  syntax: "proto3"
}
`
	req := new(pluginpb.CodeGeneratorRequest)
	if err := prototext.Unmarshal([]byte(raw), req); err != nil {
		t.Fatalf("prototext.Unmarshal: %v", err)
	}
	got := runGenerator(t, req)

	var doc struct {
		Tags  json.RawMessage `json:"tags"`
		Paths map[string]any  `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	if _, ok := doc.Paths["/v1/items/{id}"]; !ok {
		t.Fatalf("expected path /v1/items/{id}, got %v", doc.Paths)
	}
	assertJSONEqual(t, doc.Tags, []byte(`[{"name": "PublicService"}]`))
}

func TestGenerate_ComponentLinks(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_links.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Links     json.RawMessage `json:"links"`
			Responses json.RawMessage `json:"responses"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Responses json.RawMessage `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	// Declared links are emitted even when nothing uses them.
	assertJSONEqual(t, doc.Components.Links, []byte(`{
		"GetUserById": {
			"operationId": "UserService_GetUser",
			"parameters": {"id": "$response.body#/id"},
			"description": "The `+"`id`"+` in the response can be used to fetch the user."
		},
		"RenameUser": {
			"operationId": "UserService_CreateUser",
			"requestBody": "$response.body"
		}
	}`))
	assertJSONEqual(t, doc.Components.Responses, []byte(`{
		"UserCreated": {
			"description": "The user was created.",
			"links": {"GetUser": {"$ref": "#/components/links/GetUserById"}}
		}
	}`))
	assertJSONEqual(t, doc.Paths["/v1/users"]["post"].Responses, []byte(`{
		"default": {
			"description": "An unexpected error response.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/google.rpc.Status"}}}
		},
		"200": {
			"description": "The new user.",
			"content": {"application/json": {"schema": {"$ref": "#/components/schemas/lnk.v1.User"}}},
			"links": {
				"DeleteUser": {
					"operationId": "UserService_DeleteUser",
					"parameters": {"path.id": "$response.body#/id"}
				},
				"GetUser": {"$ref": "#/components/links/GetUserById"}
			}
		},
		"201": {"$ref": "#/components/responses/UserCreated"}
	}`))
}

func TestGenerate_LinkToUnknownOperation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		mutate  func(doc *options.Document, op *options.Operation)
		wantErr string
	}{
		{
			name: "component link",
			mutate: func(doc *options.Document, _ *options.Operation) {
				doc.Components.Links["GetUserById"].OperationId = "UserService_Missing"
			},
			wantErr: `openapiv3 document components: links["GetUserById"]: operation_id "UserService_Missing" doesn't name an operation of this document`,
		},
		{
			name: "response link",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Responses["200"].Links["DeleteUser"].OperationId = "UserService_Missing"
			},
			wantErr: `openapiv3 operation UserService.CreateUser: responses["200"].links["DeleteUser"]: operation_id "UserService_Missing" doesn't name an operation of this document`,
		},
		{
			name: "component response link",
			mutate: func(doc *options.Document, _ *options.Operation) {
				doc.Components.Responses["UserCreated"].Links["GetUser"] = &options.Link{OperationId: "UserService_Missing"}
			},
			wantErr: `openapiv3 document components: responses["UserCreated"].links["GetUser"]: operation_id "UserService_Missing" doesn't name an operation of this document`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := loadRequest(t, "testdata/component_links.prototext")
			file := req.GetProtoFile()[0]
			doc := proto.GetExtension(file.GetOptions(), options.E_Openapiv3Document).(*options.Document)
			op := proto.GetExtension(file.GetService()[0].GetMethod()[0].GetOptions(), options.E_Openapiv3Operation).(*options.Operation)
			tc.mutate(doc, op)
			gotErr := runGeneratorExpectError(t, req)
			if !strings.Contains(gotErr, tc.wantErr) {
				t.Errorf("error: want substring %q, got %q", tc.wantErr, gotErr)
			}
		})
	}
}

func TestConvertResponseLinks_Errors(t *testing.T) {
	t.Parallel()

	components := map[string]*Link{
		"GetUserById": {OperationID: "UserService_GetUser"},
	}
	cases := []struct {
		name    string
		links   map[string]*options.Link
		wantErr string
	}{
		{
			name:    "invalid name",
			links:   map[string]*options.Link{"get user": {OperationId: "UserService_GetUser"}},
			wantErr: `responses["200"].links["get user"]: name may only contain letters, digits`,
		},
		{
			name:    "missing operation_id",
			links:   map[string]*options.Link{"GetUser": {Description: "x"}},
			wantErr: `responses["200"].links["GetUser"]: operation_id is required`,
		},
		{
			name: "empty parameter name",
			links: map[string]*options.Link{"GetUser": {
				OperationId: "UserService_GetUser",
				Parameters:  map[string]string{"": "$response.body#/id"},
			}},
			wantErr: `responses["200"].links["GetUser"].parameters: parameter name is empty`,
		},
		{
			name:    "ref combined with other fields",
			links:   map[string]*options.Link{"GetUser": {Ref: "GetUserById", Description: "x"}},
			wantErr: `responses["200"].links["GetUser"]: ref "GetUserById" can't be combined with other fields`,
		},
		{
			name:    "undeclared ref",
			links:   map[string]*options.Link{"GetUser": {Ref: "Missing"}},
			wantErr: `responses["200"].links["GetUser"]: references undeclared component link "Missing"; add it to openapiv3_document.components.links`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := convertResponseLinks(`responses["200"]`, tc.links, components)
			if err == nil {
				t.Fatalf("want error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestConvertComponentLinks_Errors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		links   map[string]*options.Link
		wantErr string
	}{
		{
			name:    "invalid name",
			links:   map[string]*options.Link{"get/user": {OperationId: "UserService_GetUser"}},
			wantErr: `links["get/user"]: name may only contain letters, digits`,
		},
		{
			name:    "ref",
			links:   map[string]*options.Link{"GetUser": {Ref: "Other"}},
			wantErr: `links["GetUser"]: ref is not allowed on a component link`,
		},
		{
			name:    "missing operation_id",
			links:   map[string]*options.Link{"GetUser": {RequestBody: "$response.body"}},
			wantErr: `links["GetUser"]: operation_id is required`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := convertComponentLinks(tc.links)
			if err == nil {
				t.Fatalf("want error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error: want substring %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestGenerate_ComponentCallbacks(t *testing.T) {
	t.Parallel()

	req := loadRequest(t, "testdata/component_callbacks.prototext")
	got := runGenerator(t, req)

	var doc struct {
		Components struct {
			Callbacks json.RawMessage            `json:"callbacks"`
			Schemas   map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Callbacks json.RawMessage `json:"callbacks"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal output: %v\n%s", err, string(got))
	}

	assertJSONEqual(t, doc.Components.Callbacks, []byte(`{
		"Cancelled": {
			"{$request.body#/callbackUrl}/cancelled": {
				"post": {
					"requestBody": {"$ref": "#/components/requestBodies/EventBody"},
					"responses": {"2XX": {"description": "The notice was received."}}
				}
			}
		}
	}`))
	// Requests sharing an expression land in one path item.
	assertJSONEqual(t, doc.Paths["/v1/subscriptions"]["post"].Callbacks, []byte(`{
		"onCancel": {"$ref": "#/components/callbacks/Cancelled"},
		"onEvent": {
			"{$request.body#/callbackUrl}": {
				"post": {
					"summary": "Delivers an event.",
					"requestBody": {
						"content": {"application/json": {"schema": {"$ref": "#/components/schemas/cb.v1.Event"}}},
						"required": true
					},
					"responses": {"204": {"description": "The event was received."}}
				},
				"head": {"description": "Checks that the URL is reachable."}
			}
		}
	}`))
	// Only callbacks use cb.v1.Event, so its schema comes from them.
	if _, ok := doc.Components.Schemas["cb.v1.Event"]; !ok {
		t.Errorf("components.schemas is missing cb.v1.Event: %s", got)
	}
}

func TestGenerate_CallbackErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		mutate  func(doc *options.Document, op *options.Operation)
		wantErr string
	}{
		{
			name: "invalid name",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["on event"] = op.Callbacks["onEvent"]
			},
			wantErr: `openapiv3 operation EventService.Subscribe: callbacks["on event"]: name may only contain letters, digits`,
		},
		{
			name: "no requests",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests = nil
			},
			wantErr: `callbacks["onEvent"]: requests is required`,
		},
		{
			name: "ref combined with requests",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Ref = "Cancelled"
			},
			wantErr: `callbacks["onEvent"]: ref "Cancelled" can't be combined with requests`,
		},
		{
			name: "undeclared ref",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onCancel"].Ref = "Missing"
			},
			wantErr: `callbacks["onCancel"]: references undeclared component callback "Missing"; add it to openapiv3_document.components.callbacks`,
		},
		{
			name: "ref on component",
			mutate: func(doc *options.Document, _ *options.Operation) {
				doc.Components.Callbacks["Cancelled"].Ref = "Other"
			},
			wantErr: `openapiv3 document components: callbacks["Cancelled"]: ref is not allowed on a component callback`,
		},
		{
			name: "missing expression",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[1].Expression = ""
			},
			wantErr: `callbacks["onEvent"].requests[1]: expression is required`,
		},
		{
			name: "missing method",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[1].Method = ""
			},
			wantErr: `callbacks["onEvent"].requests[1]: method is required`,
		},
		{
			name: "unknown method",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[1].Method = "REPORT"
			},
			wantErr: `callbacks["onEvent"].requests[1]: method "REPORT" isn't one OpenAPI can describe`,
		},
		{
			name: "same method and expression twice",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[1].Method = "POST"
			},
			wantErr: `callbacks["onEvent"].requests[1]: another request already uses POST "{$request.body#/callbackUrl}"`,
		},
		{
			name: "request body without messages",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[0].RequestBody = &options.RequestBody{Description: "x"}
			},
			wantErr: `callbacks["onEvent"].requests[0].request_body: messages is required`,
		},
		{
			name: "undeclared request body ref",
			mutate: func(doc *options.Document, _ *options.Operation) {
				doc.Components.Callbacks["Cancelled"].Requests[0].RequestBody.Ref = "Missing"
			},
			wantErr: `callbacks["Cancelled"].requests[0].request_body: references undeclared component request body "Missing"`,
		},
		{
			name: "invalid response code",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[0].Responses["ok"] = &options.Response{Description: "x"}
			},
			wantErr: `callbacks["onEvent"].requests[0].responses: key "ok" must be an HTTP status code`,
		},
		{
			name: "response link to unknown operation",
			mutate: func(_ *options.Document, op *options.Operation) {
				op.Callbacks["onEvent"].Requests[0].Responses["204"].Links = map[string]*options.Link{
					"Next": {OperationId: "EventService_Missing"},
				}
			},
			wantErr: `openapiv3 operation EventService.Subscribe: callbacks["onEvent"].requests[0]: responses["204"].links["Next"]: operation_id "EventService_Missing" doesn't name an operation of this document`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := loadRequest(t, "testdata/component_callbacks.prototext")
			file := req.GetProtoFile()[0]
			doc := proto.GetExtension(file.GetOptions(), options.E_Openapiv3Document).(*options.Document)
			op := proto.GetExtension(file.GetService()[0].GetMethod()[0].GetOptions(), options.E_Openapiv3Operation).(*options.Operation)
			tc.mutate(doc, op)
			gotErr := runGeneratorExpectError(t, req)
			if !strings.Contains(gotErr, tc.wantErr) {
				t.Errorf("error: want substring %q, got %q", tc.wantErr, gotErr)
			}
		})
	}
}
