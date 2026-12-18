package genopenapi

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/internal/descriptor"
	"google.golang.org/grpc/grpclog"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/pluginpb"
)

// Generate produces one OpenAPI 3.1.0 JSON document per input proto file.
// Files without HTTP-bound services are skipped (no output file is emitted).
func Generate(reg *descriptor.Registry, files []*descriptor.File) ([]*pluginpb.CodeGeneratorResponse_File, error) {
	var out []*pluginpb.CodeGeneratorResponse_File
	for _, file := range files {
		doc, ok, err := generateFile(reg, file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file.GetName(), err)
		}
		if !ok {
			// No HTTP annotations found, skip file.
			continue
		}
		body, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshal %s: %w", file.GetName(), err)
		}
		base := strings.TrimSuffix(file.GetName(), path.Ext(file.GetName()))
		out = append(out, &pluginpb.CodeGeneratorResponse_File{
			Name:    proto.String(base + ".openapi.json"),
			Content: proto.String(string(body)),
		})
	}
	return out, nil
}

// generateFile builds a Document for a single proto file. The boolean return
// is false when the file has no HTTP-bound operations to emit.
func generateFile(reg *descriptor.Registry, file *descriptor.File) (*Document, bool, error) {
	name := file.GetName()
	title := strings.TrimSuffix(path.Base(name), path.Ext(name))
	doc := NewDocument(title, "1.0.0")
	d, hasDoc := fileDocumentAnnotation(file)
	if hasDoc {
		if err := applyDocumentOverride(doc, d); err != nil {
			return nil, false, err
		}
	}
	b := newSchemaBuilder(reg, doc)
	if hasDoc {
		// Component responses, request bodies and callbacks name proto messages, so they're built once the
		// schema builder exists and before any operation can reference them.
		b.linkScope = "openapiv3 document components"
		responses, err := buildComponentResponses(b, d.GetComponents().GetResponses())
		if err != nil {
			return nil, false, fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.Responses = responses
		bodies, err := buildComponentRequestBodies(b, d.GetComponents().GetRequestBodies())
		if err != nil {
			return nil, false, fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.RequestBodies = bodies
		// Callbacks last: their requests can reference component
		// responses and request bodies.
		callbacks, err := buildComponentCallbacks(b, d.GetComponents().GetCallbacks())
		if err != nil {
			return nil, false, fmt.Errorf("openapiv3 document components: %w", err)
		}
		doc.Components.Callbacks = callbacks
	}

	// Prime seenTags with any document-level annotation tags so a service's
	// default tag does not clobber the annotation-provided description.
	// applyDocumentOverride must run before this point so its tags are
	// included; the post-iteration orphan check below depends on this set
	// being complete.
	seenTags := make(map[string]bool, len(doc.Tags))
	for _, t := range doc.Tags {
		seenTags[t.Name] = true
	}

	// Tracks operationIds across all bindings of all services in this file
	// to enforce the OpenAPI 3.1.0 uniqueness rule. Generator-derived ids
	// (`<Service>_<Method>`) are naturally unique; collisions here mean
	// two annotations (or an annotation colliding with a default) chose
	// the same id.
	seenOpIDs := make(map[string]string)

	// Maps the shape of each emitted URL template (see pathShape) to the
	// template itself, so bindings that differ only in parameter names
	// share one path item.
	pathsByShape := make(map[string]string)

	// Collected as we go so we can validate against the final tag set
	// after service iteration completes (services may add their default
	// tag after their operations have already declared tags).
	var opTagRefs []opTagRef

	for _, svc := range file.Services {
		if !isVisible(serviceVisibility(svc), reg) {
			// Service is hidden by visibility rules, skip.
			continue
		}

		tag := &Tag{
			Name:        svc.GetName(),
			Description: serviceComments(svc),
		}
		if t, ok := serviceTagAnnotation(svc); ok {
			if err := applyTagOverride(tag, t); err != nil {
				return nil, false, fmt.Errorf("openapiv3 service %s: %w", svc.GetName(), err)
			}
		}
		// Track whether any HTTP operation was emitted for this service,
		// to avoid emitting a tag for a service with only hidden, unbound,
		// or unsupported-method bindings.
		hasEmittedOperation := false

		for _, method := range svc.Methods {
			if !isVisible(methodVisibility(method), reg) {
				// Method is hidden by visibility rules, skip.
				continue
			}
			for i, binding := range method.Bindings {
				if !isPathItemMethod(binding.HTTPMethod) {
					grpclog.Warningf("protoc-gen-openapiv3: skipping binding of %s.%s: HTTP method %q cannot be described in OpenAPI 3.1",
						svc.GetName(), method.GetName(), binding.HTTPMethod)
					continue
				}
				urlPath, pathParams := convertPathTemplate(binding.PathTmpl.Template)
				shape := pathShape(urlPath)
				if shared, ok := pathsByShape[shape]; ok && shared != urlPath {
					// Reuse the existing template's parameter names. A
					// binding whose method is already taken there keeps
					// its own template rather than replacing the other
					// operation.
					if item, _ := doc.Paths.Get(shared); item.Operation(binding.HTTPMethod) == nil {
						urlPath, pathParams = shared, renameToTemplate(shared, pathParams)
					}
				}
				op, err := buildOperation(b, svc, tag.Name, method, binding, i, pathParams)
				if err != nil {
					return nil, false, err
				}
				if prev, dup := seenOpIDs[op.OperationID]; dup {
					return nil, false, fmt.Errorf("openapiv3: duplicate operationId %q (used by %s and %s.%s); set a unique openapiv3_operation.operation_id",
						op.OperationID, prev, svc.GetName(), method.GetName())
				}
				seenOpIDs[op.OperationID] = svc.GetName() + "." + method.GetName()
				if err := checkSecurityRequirements(op.Security, doc.Components.SecuritySchemes); err != nil {
					return nil, false, fmt.Errorf("openapiv3: operation %q: %w", op.OperationID, err)
				}
				for _, t := range op.Tags {
					opTagRefs = append(opTagRefs, opTagRef{operationID: op.OperationID, tag: t})
				}

				item, ok := doc.Paths.Get(urlPath)
				if !ok {
					item = &PathItem{}
					doc.Paths.Set(urlPath, item)
					if _, seen := pathsByShape[shape]; !seen {
						pathsByShape[shape] = urlPath
					}
				}
				item.SetOperation(binding.HTTPMethod, op)
				hasEmittedOperation = true
			}
		}

		// Emit the service's tag if it has any emitted operations
		// and the tag hasn't already been emitted.
		if hasEmittedOperation && !seenTags[tag.Name] {
			seenTags[tag.Name] = true
			doc.Tags = append(doc.Tags, tag)
		}
	}

	// Validate that every tag referenced by an operation is declared
	// somewhere — either by a service-derived default or by a
	// document-level openapiv3_document.tags annotation. An orphan tag
	// would render as a name with no metadata in the document, which is
	// almost always a mistake (a typo, or a forgotten doc.tags entry).
	for _, ref := range opTagRefs {
		if !seenTags[ref.tag] {
			return nil, false, fmt.Errorf("openapiv3: operation %q references undeclared tag %q; add it to openapiv3_document.tags",
				ref.operationID, ref.tag)
		}
	}

	if err := checkLinkTargets(doc, b.linkTargets, seenOpIDs); err != nil {
		return nil, false, err
	}

	if doc.Paths.Len() == 0 {
		return nil, false, nil
	}
	if doc.Components.Empty() {
		doc.Components = nil
	}
	return doc, true, nil
}

// opTagRef remembers a tag reference from an operation, deferred for
// validation after service iteration completes.
type opTagRef struct {
	operationID string
	tag         string
}
