package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func docsTestDocument(t *testing.T) map[string]any {
	t.Helper()
	data, err := docsFiles.ReadFile("docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSwaggerAssetsAreEmbeddedAndUseOnlyLocalResources(t *testing.T) {
	t.Chdir(t.TempDir())
	mux := http.NewServeMux()
	registerDocsRoutes(mux)
	for _, tc := range []struct{ path, contentType string }{
		{"/swagger/", "text/html"}, {"/swagger/openapi.json", "application/json"},
		{"/swagger/swagger-initializer.js", "text/javascript"},
		{"/swagger/swagger-ui/swagger-ui-bundle.js", "text/javascript"},
		{"/swagger/swagger-ui/swagger-ui.css", "text/css"},
		{"/swagger/swagger-ui/LICENSE", "text/plain"},
		{"/swagger/swagger-ui/swagger-ui-bundle.js.LICENSE.txt", "text/plain"},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), tc.contentType) || w.Body.Len() == 0 {
			t.Fatalf("asset %s: status=%d content-type=%s", tc.path, w.Code, w.Header().Get("Content-Type"))
		}
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self'") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("asset lacks expected resource policy: %s", tc.path)
		}
	}
	for _, path := range []string{"/swagger/missing.js", "/swagger/swagger-ui/", "/swagger/docs/openapi.json"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatalf("unexpected file/directory exposure at %s: %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/swagger", nil))
	if w.Code != 301 || w.Header().Get("Location") != "/swagger/" {
		t.Fatalf("swagger redirect: %d %v", w.Code, w.Header())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/swagger/openapi.json", nil))
	if w.Code != 405 {
		t.Fatal("documentation endpoint accepted a write")
	}
	index, _ := docsFiles.ReadFile("docs/index.html")
	initializer, _ := docsFiles.ReadFile("docs/swagger-initializer.js")
	if strings.Contains(string(index), "https://") || strings.Contains(string(initializer), "https://") {
		t.Fatal("UI depends on external resources")
	}
	if !strings.Contains(string(initializer), "validatorUrl: null") || !strings.Contains(string(initializer), "persistAuthorization: false") {
		t.Fatal("UI may expose the spec to a remote validator or persist audit credentials")
	}
}

func TestOpenAPICoversAllRegisteredBRoutesAndResolvesReferences(t *testing.T) {
	doc := docsTestDocument(t)
	if doc["openapi"] != "3.0.3" {
		t.Fatal("expected OpenAPI 3.0.3")
	}
	paths := doc["paths"].(map[string]any)
	registered := make(map[string]bool)
	for _, filename := range []string{"user_handlers.go", "product_handlers.go", "order_handlers.go", "audit_handlers.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), filename, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "HandleFunc" {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			pattern, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			if pattern == "/api/audit" {
				pattern = "GET " + pattern
			}
			parts := strings.SplitN(pattern, " ", 2)
			if len(parts) == 2 && strings.HasPrefix(parts[1], "/api/") {
				registered[strings.ToLower(parts[0])+" "+parts[1]] = true
			}
			return true
		})
	}
	documented := make(map[string]bool)
	operationIDs := make(map[string]bool)
	for path, item := range paths {
		for method, rawOperation := range item.(map[string]any) {
			op := rawOperation.(map[string]any)
			documented[method+" "+path] = true
			id, _ := op["operationId"].(string)
			if id == "" || operationIDs[id] {
				t.Fatalf("missing/duplicated operationId %q", id)
			}
			operationIDs[id] = true
			responses := op["responses"].(map[string]any)
			if responses["500"] == nil || responses["405"] == nil {
				t.Fatalf("missing error response on %s %s", method, path)
			}
			security := op["security"].([]any)
			if path == "/api/audit" {
				if len(security) != 1 || responses["401"] == nil || responses["404"] == nil {
					t.Fatal("audit authentication/disabled route contract missing")
				}
			} else if len(security) != 0 {
				t.Fatalf("spec claims unimplemented authentication on %s", path)
			}
			if strings.Contains(path, "{id}") {
				found := false
				for _, p := range op["parameters"].([]any) {
					if p.(map[string]any)["$ref"] == "#/components/parameters/Id" {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing required path ID: %s", path)
				}
			}
		}
	}
	if !reflect.DeepEqual(registered, documented) {
		t.Fatalf("OpenAPI differs from actual B routes:\nregistered=%v\ndocumented=%v", registered, documented)
	}
	var check func(any)
	check = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				if !strings.HasPrefix(ref, "#/") {
					t.Fatalf("external reference breaks offline documentation: %s", ref)
				}
				var target any = doc
				for _, key := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
					object, ok := target.(map[string]any)
					if !ok {
						t.Fatalf("invalid reference %s", ref)
					}
					target = object[strings.ReplaceAll(strings.ReplaceAll(key, "~1", "/"), "~0", "~")]
					if target == nil {
						t.Fatalf("unresolved reference %s", ref)
					}
				}
			}
			for _, child := range v {
				check(child)
			}
		case []any:
			for _, child := range v {
				check(child)
			}
		}
	}
	check(doc)
}

func TestOpenAPIResponseFieldsMatchPublicDTOsAndMoneyRules(t *testing.T) {
	doc := docsTestDocument(t)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for _, tc := range []struct {
		schema string
		value  any
	}{
		{"User", userResponse{}}, {"BalanceTransaction", balanceTransactionResponse{}},
		{"Product", productResponse{}}, {"Order", orderResponse{}},
		{"OrderItem", orderItemResponse{}}, {"AuditEntry", auditResponse{}},
	} {
		properties := schemas[tc.schema].(map[string]any)["properties"].(map[string]any)
		data, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		var dto map[string]any
		if err := json.Unmarshal(data, &dto); err != nil {
			t.Fatal(err)
		}
		if len(dto) != len(properties) {
			t.Fatalf("%s field count differs: dto=%v schema=%v", tc.schema, dto, properties)
		}
		for field := range dto {
			if properties[field] == nil {
				t.Fatalf("undocumented response field %s.%s", tc.schema, field)
			}
		}
	}
	for _, schema := range []string{"CreateUser", "UpdateUser", "TopUpRequest", "CreateProduct", "UpdateProduct", "RestockRequest", "CreateOrder", "UpdateOrder", "PayOrderRequest"} {
		if schemas[schema].(map[string]any)["additionalProperties"] != false {
			t.Fatalf("request schema %s accepts unknown properties", schema)
		}
	}
	productPatch := schemas["UpdateProduct"].(map[string]any)["properties"].(map[string]any)
	userPatch := schemas["UpdateUser"].(map[string]any)["properties"].(map[string]any)
	if productPatch["is_active"].(map[string]any)["default"] != nil {
		t.Fatal("PATCH must preserve omitted is_active, not apply the create default")
	}
	if productPatch["stock_quantity"] != nil || userPatch["balance"] != nil {
		t.Fatal("spec exposes unsafe direct inventory/wallet writes")
	}
	topup := doc["paths"].(map[string]any)["/api/users/{id}/balance/topups"].(map[string]any)["post"].(map[string]any)
	responses := topup["responses"].(map[string]any)
	if responses["200"] == nil || responses["201"] == nil || responses["409"] == nil {
		t.Fatal("top-up replay/conflict responses missing")
	}
	password := schemas["CreateUser"].(map[string]any)["properties"].(map[string]any)["password"].(map[string]any)
	if password["writeOnly"] != true {
		t.Fatal("password must be writeOnly")
	}
}
