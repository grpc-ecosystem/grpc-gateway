package genopenapi

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"github.com/grpc-ecosystem/grpc-gateway/v2/protoc-gen-openapiv3/options"
	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

// Annotation lookups. Each returns (nil, false) when the extension is not
// present. A returned annotation's non-empty sub-fields replace defaults the
// generator would otherwise derive from proto comments or proto types.

func fileDocumentAnnotation(file *descriptor.File) (*options.Document, bool) {
	if file.Options == nil || !proto.HasExtension(file.Options, options.E_Openapiv3Document) {
		return nil, false
	}
	d, ok := proto.GetExtension(file.Options, options.E_Openapiv3Document).(*options.Document)
	if !ok || d == nil {
		return nil, false
	}
	return d, true
}

func serviceTagAnnotation(svc *descriptor.Service) (*options.Tag, bool) {
	if svc.Options == nil || !proto.HasExtension(svc.Options, options.E_Openapiv3Tag) {
		return nil, false
	}
	t, ok := proto.GetExtension(svc.Options, options.E_Openapiv3Tag).(*options.Tag)
	if !ok || t == nil {
		return nil, false
	}
	return t, true
}

func methodOperationAnnotation(m *descriptor.Method) (*options.Operation, bool) {
	if m.Options == nil || !proto.HasExtension(m.Options, options.E_Openapiv3Operation) {
		return nil, false
	}
	op, ok := proto.GetExtension(m.Options, options.E_Openapiv3Operation).(*options.Operation)
	if !ok || op == nil {
		return nil, false
	}
	return op, true
}

func messageSchemaAnnotation(msg *descriptor.Message) (*options.Schema, bool) {
	if msg.Options == nil || !proto.HasExtension(msg.Options, options.E_Openapiv3Schema) {
		return nil, false
	}
	s, ok := proto.GetExtension(msg.Options, options.E_Openapiv3Schema).(*options.Schema)
	if !ok || s == nil {
		return nil, false
	}
	return s, true
}

func fieldSchemaAnnotation(field *descriptor.Field) (*options.Schema, bool) {
	if field.Options == nil || !proto.HasExtension(field.Options, options.E_Openapiv3Field) {
		return nil, false
	}
	s, ok := proto.GetExtension(field.Options, options.E_Openapiv3Field).(*options.Schema)
	if !ok || s == nil {
		return nil, false
	}
	return s, true
}

// processExtensions converts a proto options extensions map (as attached to
// openapiv3_document, openapiv3_tag, openapiv3_operation, openapiv3_schema,
// and openapiv3_field annotations) into the sorted, JSON-ready form the
// generator's internal types render inline.
//
// Per the OpenAPI 3.1.0 spec
// (https://spec.openapis.org/oas/v3.1.0#specification-extensions), extension
// keys must start with "x-"; an entry that doesn't is dropped with a log
// line rather than failing generation, consistent with how this generator
// degrades other malformed annotation input (e.g. an unresolvable field
// type) elsewhere. where identifies the annotation site in that log line,
// e.g. "openapiv3_operation".
func processExtensions(where string, exts map[string]*structpb.Value) []extension {
	if len(exts) == 0 {
		return nil
	}
	out := make([]extension, 0, len(exts))
	for k, v := range exts {
		if !strings.HasPrefix(k, "x-") {
			grpclog.Infof("protoc-gen-openapiv3: %s extension key %q does not start with \"x-\"; skipping", where, k)
			continue
		}
		data, err := protojson.Marshal(v)
		if err != nil {
			grpclog.Infof("protoc-gen-openapiv3: %s extension %q: %v; skipping", where, k, err)
			continue
		}
		out = append(out, extension{key: k, value: data})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// applyDocumentOverride applies file-level Document overrides onto the
// generated OpenAPI document. Non-empty fields replace defaults; empty fields
// leave the current value untouched. Returns an error if the annotation is
// invalid — for example, a License with no name, a Server with no url, a Tag
// with no name, or any ExternalDocs without a url. All four are spec-required
// fields per OpenAPI 3.1.0. Security schemes are validated the same way, and
// document-level security requirements must name a declared scheme.
func applyDocumentOverride(doc *Document, d *options.Document) error {
	if d == nil {
		return nil
	}
	if info := d.GetInfo(); info != nil {
		if v := info.GetTitle(); v != "" {
			doc.Info.Title = v
		}
		if v := info.GetSummary(); v != "" {
			doc.Info.Summary = v
		}
		if v := info.GetDescription(); v != "" {
			doc.Info.Description = v
		}
		if v := info.GetTermsOfService(); v != "" {
			doc.Info.TermsOfService = v
		}
		if v := info.GetVersion(); v != "" {
			doc.Info.Version = v
		}
		if c := info.GetContact(); c != nil {
			doc.Info.Contact = &Contact{
				Name:  c.GetName(),
				URL:   c.GetUrl(),
				Email: c.GetEmail(),
			}
		}
		if l := info.GetLicense(); l != nil {
			if l.GetName() == "" {
				return fmt.Errorf("openapiv3 license: name is required")
			}
			doc.Info.License = &License{
				Name:       l.GetName(),
				Identifier: l.GetIdentifier(),
				URL:        l.GetUrl(),
			}
		}
		doc.Info.Extensions = processExtensions("openapiv3_document.info", info.GetExtensions())
	}
	for i, s := range d.GetServers() {
		if err := validateServer(s); err != nil {
			return fmt.Errorf("openapiv3 document servers[%d]: %w", i, err)
		}
		doc.Servers = append(doc.Servers, &Server{
			URL:         s.GetUrl(),
			Description: s.GetDescription(),
		})
	}
	if ed := d.GetExternalDocs(); ed != nil {
		if err := validateExternalDocs(ed); err != nil {
			return fmt.Errorf("openapiv3 document external_docs: %w", err)
		}
		doc.ExternalDocs = &ExternalDocs{
			Description: ed.GetDescription(),
			URL:         ed.GetUrl(),
		}
	}
	for i, t := range d.GetTags() {
		if t.GetName() == "" {
			return fmt.Errorf("openapiv3 document tags[%d]: name is required", i)
		}
		tag := &Tag{
			Name:        t.GetName(),
			Description: t.GetDescription(),
		}
		if ed := t.GetExternalDocs(); ed != nil {
			if err := validateExternalDocs(ed); err != nil {
				return fmt.Errorf("openapiv3 document tags[%d] external_docs: %w", i, err)
			}
			tag.ExternalDocs = &ExternalDocs{
				Description: ed.GetDescription(),
				URL:         ed.GetUrl(),
			}
		}
		tag.Extensions = processExtensions(fmt.Sprintf("openapiv3_document.tags[%d]", i), t.GetExtensions())
		doc.Tags = append(doc.Tags, tag)
	}
	if c := d.GetComponents(); c != nil {
		schemes, err := convertSecuritySchemes(c.GetSecuritySchemes())
		if err != nil {
			return fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.SecuritySchemes = schemes
		// Examples come first, since component parameters and headers can
		// reference them.
		examples, err := convertComponentExamples(c.GetExamples())
		if err != nil {
			return fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.Examples = examples
		params, err := convertComponentParameters(c.GetParameters(), examples)
		if err != nil {
			return fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.Parameters = params
		headers, err := convertComponentHeaders(c.GetHeaders(), examples)
		if err != nil {
			return fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.Headers = headers
		links, err := convertComponentLinks(c.GetLinks())
		if err != nil {
			return fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.Links = links
	}
	doc.Security = convertSecurityRequirements(d.GetSecurity())
	if err := checkSecurityRequirements(doc.Security, doc.Components.SecuritySchemes); err != nil {
		return fmt.Errorf("openapiv3 document %w", err)
	}
	doc.Extensions = processExtensions("openapiv3_document", d.GetExtensions())
	return nil
}

// componentNamePattern is the pattern OpenAPI 3.1.0 requires of the keys of
// a Components object.
//
// See: https://spec.openapis.org/oas/v3.1.0#components-object
var componentNamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// convertComponentExamples converts the reusable examples of a
// document-level Components annotation. Each entry is checked like an
// inline example and can't be a reference itself.
func convertComponentExamples(examples map[string]*options.Example) (map[string]*Example, error) {
	if len(examples) == 0 {
		return nil, nil
	}
	out := make(map[string]*Example, len(examples))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(examples)) {
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("examples[%q]: name may only contain letters, digits, \".\", \"-\" and \"_\"", name)
		}
		e := examples[name]
		if e.GetRef() != "" {
			return nil, fmt.Errorf("examples[%q]: ref is not allowed on a component example", name)
		}
		example, err := convertExample(e)
		if err != nil {
			return nil, fmt.Errorf("examples[%q]: %w", name, err)
		}
		out[name] = example
	}
	return out, nil
}

// convertExamples converts the named examples of a parameter or header. An
// example either sets ref, naming an entry of `components`, or describes the
// example inline. `label` prefixes error messages.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#parameterExamples
func convertExamples(label string, examples map[string]*options.Example, components map[string]*Example) (map[string]*ExampleRef, error) {
	if len(examples) == 0 {
		return nil, nil
	}
	out := make(map[string]*ExampleRef, len(examples))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(examples)) {
		elabel := fmt.Sprintf("%s.examples[%q]", label, name)
		if name == "" {
			return nil, fmt.Errorf("%s.examples: example name is empty", label)
		}
		e := examples[name]
		if ref := e.GetRef(); ref != "" {
			if exampleSetsInlineFields(e) {
				return nil, fmt.Errorf("%s: ref %q can't be combined with other fields", elabel, ref)
			}
			if components[ref] == nil {
				return nil, fmt.Errorf("%s: references undeclared component example %q; add it to openapiv3_document.components.examples", elabel, ref)
			}
			out[name] = &ExampleRef{Ref: "#/components/examples/" + ref}
			continue
		}
		example, err := convertExample(e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", elabel, err)
		}
		out[name] = &ExampleRef{Value: example}
	}
	return out, nil
}

// exampleSetsInlineFields reports whether e sets any field besides ref.
func exampleSetsInlineFields(e *options.Example) bool {
	return e.GetSummary() != "" || e.GetDescription() != "" || e.GetValue() != nil || e.GetExternalValue() != ""
}

// convertExample converts a single inline example. OpenAPI 3.1.0 says value
// and externalValue are mutually exclusive.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#exampleValue
func convertExample(e *options.Example) (*Example, error) {
	if e.GetValue() != nil && e.GetExternalValue() != "" {
		return nil, fmt.Errorf("value and external_value are mutually exclusive")
	}
	example := &Example{
		Summary:       e.GetSummary(),
		Description:   e.GetDescription(),
		ExternalValue: e.GetExternalValue(),
	}
	if v := e.GetValue(); v != nil {
		example.Value = v.AsInterface()
	}
	return example, nil
}

// convertComponentParameters converts the reusable parameters of a
// document-level Components annotation. Each entry is checked like an
// operation parameter and can't be a reference itself. `examples` holds the
// document's reusable examples, which example refs resolve against.
func convertComponentParameters(params map[string]*options.Parameter, examples map[string]*Example) (map[string]*Parameter, error) {
	if len(params) == 0 {
		return nil, nil
	}
	out := make(map[string]*Parameter, len(params))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("parameters[%q]: name may only contain letters, digits, \".\", \"-\" and \"_\"", name)
		}
		p := params[name]
		if p.GetRef() != "" {
			return nil, fmt.Errorf("parameters[%q]: ref is not allowed on a component parameter", name)
		}
		param, err := convertParameter(p, examples)
		if err != nil {
			return nil, fmt.Errorf("parameters[%q]: %w", name, err)
		}
		out[name] = param
	}
	return out, nil
}

// convertComponentHeaders converts the reusable response headers of a
// document-level Components annotation. Each entry is checked like a
// response header and can't be a reference itself.
func convertComponentHeaders(headers map[string]*options.Header, examples map[string]*Example) (map[string]*Header, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	out := make(map[string]*Header, len(headers))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("headers[%q]: name may only contain letters, digits, \".\", \"-\" and \"_\"", name)
		}
		h := headers[name]
		if h.GetRef() != "" {
			return nil, fmt.Errorf("headers[%q]: ref is not allowed on a component header", name)
		}
		header, err := convertHeader(h, examples)
		if err != nil {
			return nil, fmt.Errorf("headers[%q]: %w", name, err)
		}
		out[name] = header
	}
	return out, nil
}

// convertResponseHeaders converts the headers of a response annotation. A
// header either sets ref, naming an entry of `components`, or describes the
// header inline. Header names are compared case-insensitively, and
// Content-Type is refused since OpenAPI 3.1.0 says it SHALL be ignored.
// `label` prefixes error messages, for example `responses["404"]`.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#responseHeaders
func convertResponseHeaders(label string, headers map[string]*options.Header, components map[string]*Header, examples map[string]*Example) (map[string]*HeaderRef, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	out := make(map[string]*HeaderRef, len(headers))
	seen := make(map[string]string, len(headers))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		hlabel := fmt.Sprintf("%s.headers[%q]", label, name)
		if name == "" {
			return nil, fmt.Errorf("%s.headers: header name is empty", label)
		}
		lower := strings.ToLower(name)
		if lower == "content-type" {
			return nil, fmt.Errorf("%s: Content-Type is ignored by OpenAPI 3.1.0 in response headers; it comes from the media types", hlabel)
		}
		if prev, ok := seen[lower]; ok {
			return nil, fmt.Errorf("%s: duplicates header %q", hlabel, prev)
		}
		seen[lower] = name
		h := headers[name]
		if ref := h.GetRef(); ref != "" {
			if headerSetsInlineFields(h) {
				return nil, fmt.Errorf("%s: ref %q can't be combined with other fields", hlabel, ref)
			}
			if components[ref] == nil {
				return nil, fmt.Errorf("%s: references undeclared component header %q; add it to openapiv3_document.components.headers", hlabel, ref)
			}
			out[name] = &HeaderRef{Ref: "#/components/headers/" + ref}
			continue
		}
		header, err := convertHeader(h, examples)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", hlabel, err)
		}
		out[name] = &HeaderRef{Value: header}
	}
	return out, nil
}

// headerSetsInlineFields reports whether h sets any field besides ref.
func headerSetsInlineFields(h *options.Header) bool {
	return h.GetDescription() != "" || h.GetRequired() || h.GetDeprecated() ||
		h.GetType() != options.Parameter_TYPE_UNSPECIFIED || h.GetFormat() != "" ||
		len(h.GetExamples()) > 0
}

// convertHeader converts a single inline response header. `examples` holds
// the document's reusable examples, which example refs resolve against.
func convertHeader(h *options.Header, examples map[string]*Example) (*Header, error) {
	named, err := convertExamples("header", h.GetExamples(), examples)
	if err != nil {
		return nil, err
	}
	return &Header{
		Description: h.GetDescription(),
		Required:    h.GetRequired(),
		Deprecated:  h.GetDeprecated(),
		Schema: &SchemaOrRef{Value: &Schema{
			Type:   SchemaType{parameterType(h.GetType())},
			Format: h.GetFormat(),
		}},
		Examples: named,
	}, nil
}

// convertComponentLinks converts the reusable links of a document-level
// Components annotation. Each entry is checked like a response link and
// can't be a reference itself.
func convertComponentLinks(links map[string]*options.Link) (map[string]*Link, error) {
	if len(links) == 0 {
		return nil, nil
	}
	out := make(map[string]*Link, len(links))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(links)) {
		label := fmt.Sprintf("links[%q]", name)
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s: name may only contain letters, digits, \".\", \"-\" and \"_\"", label)
		}
		l := links[name]
		if l.GetRef() != "" {
			return nil, fmt.Errorf("%s: ref is not allowed on a component link", label)
		}
		v, err := convertLink(label, l)
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

// convertResponseLinks converts the links of a response annotation. A link
// either sets ref, naming an entry of `components`, or describes the link
// inline. `label` prefixes error messages, for example `responses["200"]`.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#responseLinks
func convertResponseLinks(label string, links map[string]*options.Link, components map[string]*Link) (map[string]*LinkRef, error) {
	if len(links) == 0 {
		return nil, nil
	}
	out := make(map[string]*LinkRef, len(links))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(links)) {
		llabel := fmt.Sprintf("%s.links[%q]", label, name)
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s: name may only contain letters, digits, \".\", \"-\" and \"_\"", llabel)
		}
		l := links[name]
		if ref := l.GetRef(); ref != "" {
			if linkSetsInlineFields(l) {
				return nil, fmt.Errorf("%s: ref %q can't be combined with other fields", llabel, ref)
			}
			if components[ref] == nil {
				return nil, fmt.Errorf("%s: references undeclared component link %q; add it to openapiv3_document.components.links", llabel, ref)
			}
			out[name] = &LinkRef{Ref: "#/components/links/" + ref}
			continue
		}
		v, err := convertLink(llabel, l)
		if err != nil {
			return nil, err
		}
		out[name] = &LinkRef{Value: v}
	}
	return out, nil
}

// linkSetsInlineFields reports whether l sets any field besides ref.
func linkSetsInlineFields(l *options.Link) bool {
	return l.GetOperationId() != "" || len(l.GetParameters()) > 0 || l.GetRequestBody() != "" || l.GetDescription() != ""
}

// convertLink converts a single inline link. operation_id is required; the
// generator only describes operations by operationId, so a link can't
// point at an operation in another document.
func convertLink(label string, l *options.Link) (*Link, error) {
	if l.GetOperationId() == "" {
		return nil, fmt.Errorf("%s: operation_id is required", label)
	}
	if _, ok := l.GetParameters()[""]; ok {
		return nil, fmt.Errorf("%s.parameters: parameter name is empty", label)
	}
	return &Link{
		OperationID: l.GetOperationId(),
		Parameters:  maps.Clone(l.GetParameters()),
		RequestBody: l.GetRequestBody(),
		Description: l.GetDescription(),
	}, nil
}

// checkLinkTargets checks that every link, inline or under components,
// points at an operation of the document. `targets` are the inline response
// links recorded while building, `opIDs` the operationIds of the document.
func checkLinkTargets(doc *Document, targets []linkTarget, opIDs map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(doc.Components.Links)) {
		targets = append(targets, linkTarget{
			label:       fmt.Sprintf("openapiv3 document components: links[%q]", name),
			operationID: doc.Components.Links[name].OperationID,
		})
	}
	for _, t := range targets {
		if _, ok := opIDs[t.operationID]; !ok {
			return fmt.Errorf("%s: operation_id %q doesn't name an operation of this document", t.label, t.operationID)
		}
	}
	return nil
}

// convertSecuritySchemes converts the security schemes of a document-level
// Components annotation. Returns an error if a key isn't a valid OpenAPI
// component name or a scheme is missing a field the OpenAPI 3.1.0 spec
// requires for its type.
func convertSecuritySchemes(schemes map[string]*options.SecurityScheme) (map[string]*SecurityScheme, error) {
	if len(schemes) == 0 {
		return nil, nil
	}
	out := make(map[string]*SecurityScheme, len(schemes))
	// Iterate in sorted order so that error messages are deterministic.
	for _, name := range slices.Sorted(maps.Keys(schemes)) {
		if !componentNamePattern.MatchString(name) {
			return nil, fmt.Errorf("security_schemes[%q]: name may only contain letters, digits, \".\", \"-\" and \"_\"", name)
		}
		s, err := convertSecurityScheme(schemes[name])
		if err != nil {
			return nil, fmt.Errorf("security_schemes[%q]: %w", name, err)
		}
		out[name] = s
	}
	return out, nil
}

// convertSecurityScheme converts a single security scheme. The type and in
// values and the fields required for each type are the ones listed in the
// Security Scheme Object's fixed fields.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#security-scheme-object
func convertSecurityScheme(s *options.SecurityScheme) (*SecurityScheme, error) {
	out := &SecurityScheme{Description: s.GetDescription()}
	// See: https://spec.openapis.org/oas/v3.1.0#securitySchemeType
	switch s.GetType() {
	case options.SecurityScheme_TYPE_API_KEY:
		out.Type = "apiKey"
		if s.GetName() == "" {
			return nil, fmt.Errorf("name is required for apiKey security schemes")
		}
		out.Name = s.GetName()
		// See: https://spec.openapis.org/oas/v3.1.0#securitySchemeIn
		switch s.GetIn() {
		case options.SecurityScheme_IN_QUERY:
			out.In = "query"
		case options.SecurityScheme_IN_HEADER:
			out.In = "header"
		case options.SecurityScheme_IN_COOKIE:
			out.In = "cookie"
		default:
			return nil, fmt.Errorf("in is required for apiKey security schemes")
		}
	case options.SecurityScheme_TYPE_HTTP:
		out.Type = "http"
		if s.GetScheme() == "" {
			return nil, fmt.Errorf("scheme is required for http security schemes")
		}
		out.Scheme = s.GetScheme()
		out.BearerFormat = s.GetBearerFormat()
	case options.SecurityScheme_TYPE_MUTUAL_TLS:
		out.Type = "mutualTLS"
	case options.SecurityScheme_TYPE_OAUTH2:
		out.Type = "oauth2"
		flows, err := convertOAuthFlows(s.GetFlows())
		if err != nil {
			return nil, err
		}
		out.Flows = flows
	case options.SecurityScheme_TYPE_OPEN_ID_CONNECT:
		out.Type = "openIdConnect"
		if s.GetOpenIdConnectUrl() == "" {
			return nil, fmt.Errorf("open_id_connect_url is required for openIdConnect security schemes")
		}
		out.OpenIDConnectURL = s.GetOpenIdConnectUrl()
	default:
		return nil, fmt.Errorf("type is required")
	}
	return out, nil
}

// convertOAuthFlows converts the flows of an oauth2 security scheme. Which
// URLs are required depends on the flow, as listed in the OAuth Flow Object's
// fixed fields.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#oauth-flows-object
func convertOAuthFlows(f *options.OAuthFlows) (*OAuthFlows, error) {
	if f == nil {
		return nil, fmt.Errorf("flows is required for oauth2 security schemes")
	}
	var (
		out OAuthFlows
		err error
	)
	if out.Implicit, err = convertOAuthFlow("implicit", f.GetImplicit(), true, false); err != nil {
		return nil, err
	}
	if out.Password, err = convertOAuthFlow("password", f.GetPassword(), false, true); err != nil {
		return nil, err
	}
	if out.ClientCredentials, err = convertOAuthFlow("client_credentials", f.GetClientCredentials(), false, true); err != nil {
		return nil, err
	}
	if out.AuthorizationCode, err = convertOAuthFlow("authorization_code", f.GetAuthorizationCode(), true, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// convertOAuthFlow converts a single OAuth flow, enforcing the URLs the
// OpenAPI 3.1.0 spec requires for that flow type. A nil flow is not
// supported by the scheme and converts to nil.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#oauth-flow-object
func convertOAuthFlow(name string, f *options.OAuthFlow, needAuthorizationURL, needTokenURL bool) (*OAuthFlow, error) {
	if f == nil {
		return nil, nil
	}
	if needAuthorizationURL && f.GetAuthorizationUrl() == "" {
		return nil, fmt.Errorf("flows.%s: authorization_url is required", name)
	}
	if needTokenURL && f.GetTokenUrl() == "" {
		return nil, fmt.Errorf("flows.%s: token_url is required", name)
	}
	out := &OAuthFlow{
		AuthorizationURL: f.GetAuthorizationUrl(),
		TokenURL:         f.GetTokenUrl(),
		RefreshURL:       f.GetRefreshUrl(),
		// scopes is required by the spec, even when empty.
		Scopes: make(map[string]string, len(f.GetScopes())),
	}
	maps.Copy(out.Scopes, f.GetScopes())
	return out, nil
}

// convertSecurityRequirements converts security requirements from a
// Document or Operation annotation. An empty requirement is kept, since it
// renders as {} and marks security as optional.
func convertSecurityRequirements(reqs []*options.SecurityRequirement) []SecurityRequirement {
	if len(reqs) == 0 {
		return nil
	}
	out := make([]SecurityRequirement, 0, len(reqs))
	for _, r := range reqs {
		req := make(SecurityRequirement, len(r.GetSchemes()))
		for name, scopes := range r.GetSchemes() {
			// The scopes array is required, even when empty.
			req[name] = append([]string{}, scopes.GetScopes()...)
		}
		out = append(out, req)
	}
	return out
}

// checkSecurityRequirements verifies that every scheme named by reqs is
// declared in schemes, as required by the OpenAPI 3.1.0 spec.
func checkSecurityRequirements(reqs []SecurityRequirement, schemes map[string]*SecurityScheme) error {
	for i, req := range reqs {
		for _, name := range slices.Sorted(maps.Keys(req)) {
			if _, ok := schemes[name]; !ok {
				return fmt.Errorf("security[%d]: references undeclared security scheme %q; add it to openapiv3_document.components.security_schemes", i, name)
			}
		}
	}
	return nil
}

// validateServer enforces the OpenAPI 3.1.0 Server Object's required `url`
// field. Empty url is invalid even though `description` alone may look
// useful in proto.
func validateServer(s *options.Server) error {
	if s.GetUrl() == "" {
		return fmt.Errorf("server: url is required")
	}
	return nil
}

// validateExternalDocs enforces the OpenAPI 3.1.0 External Documentation
// Object's required `url` field.
func validateExternalDocs(ed *options.ExternalDocs) error {
	if ed.GetUrl() == "" {
		return fmt.Errorf("external_docs: url is required")
	}
	return nil
}

// applyTagOverride applies a service-level Tag annotation onto the tag
// generated for the service. Non-empty fields replace the defaults (the
// service name and its leading comment). Returns an error if the annotation
// contains an external_docs without a url, which is spec-required per
// OpenAPI 3.1.0.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#tag-object
func applyTagOverride(tag *Tag, t *options.Tag) error {
	if t == nil {
		return nil
	}
	if v := t.GetName(); v != "" {
		tag.Name = v
	}
	if v := t.GetDescription(); v != "" {
		tag.Description = v
	}
	if ed := t.GetExternalDocs(); ed != nil {
		if err := validateExternalDocs(ed); err != nil {
			return err
		}
		tag.ExternalDocs = &ExternalDocs{
			Description: ed.GetDescription(),
			URL:         ed.GetUrl(),
		}
	}
	tag.Extensions = processExtensions("openapiv3_tag", t.GetExtensions())
	return nil
}

// applyOperationOverride applies method-level Operation overrides onto the
// generated operation. Annotation values replace comment-derived summary and
// description; a non-empty tag list replaces the default (the service name);
// servers from the annotation are appended to any defaults; security
// requirements replace the document-level ones; header and cookie
// parameters are appended after the derived path and query parameters. The
// annotation `deprecated` flag is one-way: it can flip deprecation on, but
// cannot clear a flag inherited from the proto cascade.
//
// Returns an error if the annotation contains an external_docs without a url
// or a server without a url, both spec-required per OpenAPI 3.1.0, or a
// parameter that convertParameters refuses. `components` holds the
// document's reusable parameters, which parameter refs resolve against, and
// `examples` its reusable examples.
func applyOperationOverride(op *Operation, o *options.Operation, components map[string]*Parameter, examples map[string]*Example) error {
	if o == nil {
		return nil
	}
	if tags := o.GetTags(); len(tags) > 0 {
		op.Tags = tags
	}
	if v := o.GetSummary(); v != "" {
		op.Summary = v
	}
	if v := o.GetDescription(); v != "" {
		op.Description = v
	}
	if v := o.GetOperationId(); v != "" {
		op.OperationID = v
	}
	if ed := o.GetExternalDocs(); ed != nil {
		if err := validateExternalDocs(ed); err != nil {
			return fmt.Errorf("external_docs: %w", err)
		}
		op.ExternalDocs = &ExternalDocs{
			Description: ed.GetDescription(),
			URL:         ed.GetUrl(),
		}
	}
	op.Deprecated = op.Deprecated || o.GetDeprecated()
	for i, s := range o.GetServers() {
		if err := validateServer(s); err != nil {
			return fmt.Errorf("servers[%d]: %w", i, err)
		}
		op.Servers = append(op.Servers, &Server{
			URL:         s.GetUrl(),
			Description: s.GetDescription(),
		})
	}
	op.Security = convertSecurityRequirements(o.GetSecurity())
	params, err := convertParameters(o.GetParameters(), components, examples)
	if err != nil {
		return err
	}
	op.Parameters = append(op.Parameters, params...)
	op.Extensions = processExtensions("openapiv3_operation", o.GetExtensions())
	return nil
}

// convertParameters converts the header and cookie parameters of an
// operation-level annotation. A parameter either sets ref, naming an entry
// of `components`, or describes the parameter inline. A parameter is
// identified by its location and name, after resolving refs, so two
// parameters may not share both; header names are compared
// case-insensitively, as HTTP header names are.
//
// Spec: https://spec.openapis.org/oas/v3.1.0#parameter-object
func convertParameters(params []*options.Parameter, components map[string]*Parameter, examples map[string]*Example) ([]*ParameterRef, error) {
	out := make([]*ParameterRef, 0, len(params))
	type seenParam struct {
		index int
		name  string
	}
	seen := make(map[string]seenParam, len(params))
	for i, p := range params {
		var param *Parameter
		var ref *ParameterRef
		if name := p.GetRef(); name != "" {
			if parameterSetsInlineFields(p) {
				return nil, fmt.Errorf("parameters[%d]: ref %q can't be combined with other fields", i, name)
			}
			param = components[name]
			if param == nil {
				return nil, fmt.Errorf("parameters[%d]: references undeclared component parameter %q; add it to openapiv3_document.components.parameters", i, name)
			}
			ref = &ParameterRef{Ref: "#/components/parameters/" + name}
		} else {
			var err error
			param, err = convertParameter(p, examples)
			if err != nil {
				return nil, fmt.Errorf("parameters[%d]: %w", i, err)
			}
			ref = &ParameterRef{Value: param}
		}
		key := param.In + ":" + param.Name
		if param.In == "header" {
			key = param.In + ":" + strings.ToLower(param.Name)
		}
		if prev, ok := seen[key]; ok {
			return nil, fmt.Errorf("parameters[%d]: duplicates %s parameter %q at parameters[%d]", i, param.In, prev.name, prev.index)
		}
		seen[key] = seenParam{index: i, name: param.Name}
		out = append(out, ref)
	}
	return out, nil
}

// parameterSetsInlineFields reports whether p sets any field besides ref.
func parameterSetsInlineFields(p *options.Parameter) bool {
	return p.GetName() != "" || p.GetIn() != options.Parameter_IN_UNSPECIFIED ||
		p.GetDescription() != "" || p.GetRequired() || p.GetDeprecated() ||
		p.GetType() != options.Parameter_TYPE_UNSPECIFIED || p.GetFormat() != "" ||
		len(p.GetExamples()) > 0
}

// convertParameter converts a single inline header or cookie parameter.
// Name and in are required. A header named Accept, Content-Type or
// Authorization is refused, since OpenAPI 3.1.0 says such a parameter
// SHALL be ignored. `examples` holds the document's reusable examples, which
// example refs resolve against.
func convertParameter(p *options.Parameter, examples map[string]*Example) (*Parameter, error) {
	name := p.GetName()
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	var in string
	// See: https://spec.openapis.org/oas/v3.1.0#parameterIn
	switch p.GetIn() {
	case options.Parameter_IN_HEADER:
		in = "header"
		switch strings.ToLower(name) {
		case "accept", "content-type", "authorization":
			return nil, fmt.Errorf("header parameter %q is ignored by OpenAPI 3.1.0: Accept and Content-Type come from the media types, Authorization from security", name)
		}
	case options.Parameter_IN_COOKIE:
		in = "cookie"
	default:
		return nil, fmt.Errorf("in is required")
	}
	named, err := convertExamples("parameter", p.GetExamples(), examples)
	if err != nil {
		return nil, err
	}
	return &Parameter{
		Name:        name,
		In:          in,
		Description: p.GetDescription(),
		Required:    p.GetRequired(),
		Deprecated:  p.GetDeprecated(),
		Schema: &SchemaOrRef{Value: &Schema{
			Type:   SchemaType{parameterType(p.GetType())},
			Format: p.GetFormat(),
		}},
		Examples: named,
	}, nil
}

// parameterType returns the JSON Schema type of a header or cookie
// parameter. An unset type is a string, which is what the value is on the
// wire.
func parameterType(t options.Parameter_Type) string {
	switch t {
	case options.Parameter_TYPE_NUMBER:
		return "number"
	case options.Parameter_TYPE_INTEGER:
		return "integer"
	case options.Parameter_TYPE_BOOLEAN:
		return "boolean"
	default:
		return "string"
	}
}

// applySchemaBodyOverride applies the title, deprecated, extensions,
// default and examples fields from a Schema annotation onto a schema body. Used for both message-level and
// field-level annotations. For $ref-typed fields the caller must first
// ensure an allOf wrapper exists, since neither field can sit alongside
// $ref without one. The annotation `deprecated` flag is one-way: it can
// flip deprecation on, but cannot clear a flag inherited from the proto
// cascade.
func applySchemaBodyOverride(s *Schema, o *options.Schema) {
	if o == nil {
		return
	}
	if v := o.GetTitle(); v != "" {
		s.Title = v
	}
	s.Deprecated = s.Deprecated || o.GetDeprecated()
	if len(o.GetExtensions()) > 0 {
		// Shared by openapiv3_schema (message-level) and openapiv3_field
		// (field-level) annotations; the generic label covers both.
		s.Extensions = processExtensions("openapiv3_schema/openapiv3_field", o.GetExtensions())
	}
	if v := o.GetDefault(); v != nil {
		s.Default = v.AsInterface()
	}
	if examples := o.GetExamples(); len(examples) > 0 {
		s.Examples = make([]any, 0, len(examples))
		for _, v := range examples {
			s.Examples = append(s.Examples, v.AsInterface())
		}
	}
}

// applyMessageSchemaOverride applies a message-level Schema annotation onto
// a component schema.
func applyMessageSchemaOverride(s *Schema, o *options.Schema) {
	if o == nil {
		return
	}
	applySchemaBodyOverride(s, o)
	if v := o.GetDescription(); v != "" {
		s.Description = v
	}
}

// annotationNeedsSchemaBody reports whether a field annotation sets anything
// that cannot be expressed as a $ref sibling in OpenAPI 3.1.0. `title`,
// `deprecated`, `extensions`, `default` and `examples` all require a real
// schema body;
// `description` can sit as a $ref sibling directly. Used by propertySchema
// to decide when a referenced field needs an allOf wrapper.
func annotationNeedsSchemaBody(o *options.Schema) bool {
	if o == nil {
		return false
	}
	return o.GetTitle() != "" || o.GetDeprecated() || len(o.GetExtensions()) > 0 ||
		o.GetDefault() != nil || len(o.GetExamples()) > 0 || hasValueValidation(o)
}

// hasSchemaField reports whether the named field of a Schema annotation is
// set. It goes through protoreflect so that it works the same with the open,
// hybrid and opaque Go APIs, which don't all have Has methods or exported
// fields.
func hasSchemaField(o *options.Schema, name protoreflect.Name) bool {
	m := o.ProtoReflect()
	return m.Has(m.Descriptor().Fields().ByName(name))
}

// hasValueValidation reports whether a Schema annotation sets a validation
// keyword that constrains a single value (a number or a string).
func hasValueValidation(o *options.Schema) bool {
	return hasSchemaField(o, "multiple_of") || hasSchemaField(o, "maximum") || hasSchemaField(o, "exclusive_maximum") ||
		hasSchemaField(o, "minimum") || hasSchemaField(o, "exclusive_minimum") ||
		hasSchemaField(o, "max_length") || hasSchemaField(o, "min_length") || o.GetPattern() != ""
}

// hasArrayValidation reports whether a Schema annotation sets a validation
// keyword that constrains an array.
func hasArrayValidation(o *options.Schema) bool {
	return hasSchemaField(o, "max_items") || hasSchemaField(o, "min_items") || o.GetUniqueItems()
}

// applyValueValidation copies the value validation keywords of a field-level
// Schema annotation onto a schema body.
func applyValueValidation(s *Schema, o *options.Schema) {
	if hasSchemaField(o, "multiple_of") {
		s.MultipleOf = proto.Float64(o.GetMultipleOf())
	}
	if hasSchemaField(o, "maximum") {
		s.Maximum = proto.Float64(o.GetMaximum())
	}
	if hasSchemaField(o, "exclusive_maximum") {
		s.ExclusiveMaximum = proto.Float64(o.GetExclusiveMaximum())
	}
	if hasSchemaField(o, "minimum") {
		s.Minimum = proto.Float64(o.GetMinimum())
	}
	if hasSchemaField(o, "exclusive_minimum") {
		s.ExclusiveMinimum = proto.Float64(o.GetExclusiveMinimum())
	}
	if hasSchemaField(o, "max_length") {
		s.MaxLength = proto.Uint64(o.GetMaxLength())
	}
	if hasSchemaField(o, "min_length") {
		s.MinLength = proto.Uint64(o.GetMinLength())
	}
	if v := o.GetPattern(); v != "" {
		s.Pattern = v
	}
}

// applyArrayValidation copies the array validation keywords of a field-level
// Schema annotation onto an array schema.
func applyArrayValidation(s *Schema, o *options.Schema) {
	if hasSchemaField(o, "max_items") {
		s.MaxItems = proto.Uint64(o.GetMaxItems())
	}
	if hasSchemaField(o, "min_items") {
		s.MinItems = proto.Uint64(o.GetMinItems())
	}
	s.UniqueItems = s.UniqueItems || o.GetUniqueItems()
}

// withValueValidation returns the item or map value schema with the value
// validation keywords of a field-level annotation applied. A $ref is wrapped
// in allOf, since the keywords can't sit next to it.
func withValueValidation(item *SchemaOrRef, o *options.Schema) *SchemaOrRef {
	if item == nil || !hasValueValidation(o) {
		return item
	}
	if item.Ref != "" {
		wrapped := &Schema{AllOf: []*SchemaOrRef{{Ref: item.Ref}}}
		applyValueValidation(wrapped, o)
		return &SchemaOrRef{Value: wrapped}
	}
	if item.Value != nil {
		applyValueValidation(item.Value, o)
	}
	return item
}

// validateSchemaValidation checks the validation keywords of a field-level
// Schema annotation for values that can't be valid JSON Schema.
func validateSchemaValidation(o *options.Schema) error {
	if o == nil {
		return nil
	}
	if hasSchemaField(o, "multiple_of") && o.GetMultipleOf() <= 0 {
		return fmt.Errorf("multiple_of must be greater than 0, got %v", o.GetMultipleOf())
	}
	if hasSchemaField(o, "minimum") && hasSchemaField(o, "maximum") && o.GetMinimum() > o.GetMaximum() {
		return fmt.Errorf("minimum %v is greater than maximum %v", o.GetMinimum(), o.GetMaximum())
	}
	if hasSchemaField(o, "min_length") && hasSchemaField(o, "max_length") && o.GetMinLength() > o.GetMaxLength() {
		return fmt.Errorf("min_length %d is greater than max_length %d", o.GetMinLength(), o.GetMaxLength())
	}
	if hasSchemaField(o, "min_items") && hasSchemaField(o, "max_items") && o.GetMinItems() > o.GetMaxItems() {
		return fmt.Errorf("min_items %d is greater than max_items %d", o.GetMinItems(), o.GetMaxItems())
	}
	return nil
}
