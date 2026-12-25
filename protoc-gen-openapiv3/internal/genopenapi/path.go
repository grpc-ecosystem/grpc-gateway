package genopenapi

import (
	"fmt"
	"regexp"
	"strings"
)

// pathParamPattern matches a single proto path parameter expression with an
// optional `=constraint` clause, e.g. {field} or {field=lit/*/lit/*}.
var pathParamPattern = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_.]*)(?:=([^}]*))?\}`)

// pathParam describes one OpenAPI path parameter synthesized from the
// expansion of a proto URL template.
//
// fieldName is the proto request field this parameter ultimately populates
// (e.g. "name"). openAPIName is the unique name as it appears in the OpenAPI
// URL — usually equal to fieldName, but with a "_<n>" suffix when one proto
// field expands into multiple wildcards. partial is set when the parameter
// holds only a part of the field's value, because the template also has literal
// segments or other wildcards for the field.
type pathParam struct {
	openAPIName string
	fieldName   string
	partial     bool
}

// convertPathTemplate translates a proto HTTP rule URL template to an OpenAPI
// URL template plus the list of synthetic OpenAPI path parameters in URL
// order.
//
// The proto rule {name=shelves/*} matches URLs of the form /shelves/<id> and
// sets the proto field `name` to the full matched substring (e.g.
// "shelves/abc"). The literal portion is part of the URL the client must
// send. This expansion emits the literal verbatim and synthesizes one OpenAPI parameter
// per wildcard:
//
//	/v1/{name}                   → /v1/{name}
//	/v1/{name=shelves/*}         → /v1/shelves/{name}
//	/v1/{name=shelves/*/books/*} → /v1/shelves/{name}/books/{name_1}
//	/v1/{name=files/**}          → /v1/files/{name}
//
// Synthetic OpenAPI parameter names do not need to match any single proto
// field — they exist only so the generated URL is valid OpenAPI 3.1. The
// grpc-gateway runtime reconstructs the original proto value from the full
// matched substring.
func convertPathTemplate(template string) (string, []pathParam) {
	var params []pathParam
	out := pathParamPattern.ReplaceAllStringFunc(template, func(match string) string {
		sub := pathParamPattern.FindStringSubmatch(match)
		field, constraint := sub[1], sub[2]
		if constraint == "" {
			params = append(params, pathParam{openAPIName: field, fieldName: field})
			return "{" + field + "}"
		}
		var b strings.Builder
		wildIdx := 0
		partial := constraint != "*" && constraint != "**"
		for i, segment := range strings.Split(constraint, "/") {
			if i > 0 {
				b.WriteByte('/')
			}
			// Both single-wildcard (*) and double-wildcard (**) produce one
			// parameter placeholder. The gateway runtime reconstructs the full
			// captured value from the matched URL regardless of segment count,
			// so ** collapses to a single param just like *.
			if segment != "*" && segment != "**" {
				b.WriteString(segment)
				continue
			}
			name := field
			if wildIdx > 0 {
				name = fmt.Sprintf("%s_%d", field, wildIdx)
			}
			b.WriteString("{" + name + "}")
			params = append(params, pathParam{openAPIName: name, fieldName: field, partial: partial})
			wildIdx++
		}
		return b.String()
	})
	return out, params
}

// templateParamPattern matches one parameter of an OpenAPI URL template.
var templateParamPattern = regexp.MustCompile(`\{[^}]*\}`)

// pathShape strips the parameter names from an OpenAPI URL template.
// OpenAPI treats templates of the same shape as the same path, so
// /v1/things/{id} and /v1/things/{thing.id} must not both appear in a
// document.
func pathShape(urlPath string) string {
	return templateParamPattern.ReplaceAllString(urlPath, "{}")
}

// renameToTemplate gives pathParams the parameter names of template, which
// has the same shape as the URL the parameters were built for.
func renameToTemplate(template string, pathParams []pathParam) []pathParam {
	names := templateParamPattern.FindAllString(template, -1)
	renamed := make([]pathParam, len(pathParams))
	for i, p := range pathParams {
		p.openAPIName = strings.Trim(names[i], "{}")
		renamed[i] = p
	}
	return renamed
}
