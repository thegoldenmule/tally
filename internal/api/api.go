// Package api is tally's HTTP API (contract C4, PLAN.md §9): huma v2 on the
// standard library mux (humago adapter), OpenAPI 3.1, and SSE.
//
// Layout, so that Phase 4 slices own disjoint files:
//   - api.go (this file): the huma configuration and spec generation.
//   - register.go: [Deps] and [Register], which call one Register per slice.
//   - apitypes/: request/response types shared by several slices.
//   - days/ (WP H), catalog/ (WP I), system/ (WP J), sources/ (WP K),
//     live/ (Phase 3 H0, WP D's SSE hub): each slice's operations, types and
//     handlers.
//
// The server parts (listener, Host allowlist, CrossOriginProtection, auth,
// static UI) belong to WP D and wrap the mux; they are not in this package.
// The spec is generated from the code: `tally openapi > api/openapi.yaml`,
// then openapi-typescript produces ui/src/api/schema.d.ts (`task gen`).
package api

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

// Version is the API contract version in the spec's info.version. It is not
// the binary version, so the committed spec does not change on every build.
const Version = "1"

// OpenAPIPath serves the spec at /api/openapi.json and /api/openapi.yaml.
const OpenAPIPath = "/api/openapi"

func init() {
	// Arrays in tally responses are never null (internal/model convention),
	// so the generated TypeScript types use T[] rather than T[] | null.
	huma.DefaultArrayNullable = false
}

// Config returns the huma configuration: OpenAPI 3.1, no docs UI (it would
// load assets from a CDN, PLAN.md §1) and no $schema links in responses.
func Config() huma.Config {
	c := huma.DefaultConfig("tally", Version)
	c.Info.Description = "Local API of the tally daemon. Served on 127.0.0.1 only; see PLAN.md §9 and §10.5."
	c.OpenAPIPath = OpenAPIPath
	c.DocsPath = ""
	c.SchemasPath = ""
	c.CreateHooks = nil
	return c
}

// New registers every operation on mux and returns the API.
func New(mux *http.ServeMux, d Deps) huma.API {
	a := humago.New(mux, Config())
	Register(a, d)
	return a
}

// SpecYAML returns the OpenAPI 3.1 document for the full API with stub
// dependencies, for `tally openapi`.
func SpecYAML() ([]byte, error) {
	return New(http.NewServeMux(), Deps{}).OpenAPI().YAML()
}
