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

func TestOpenAPICoversAllRegisteredCRUDAndFinancialRoutesAndResolvesReferences(t *testing.T) {
	doc := docsTestDocument(t)
	if doc["openapi"] != "3.0.3" {
		t.Fatal("expected OpenAPI 3.0.3")
	}
	paths := doc["paths"].(map[string]any)
	registered := make(map[string]bool)
	for _, filename := range []string{"user_handlers.go", "product_handlers.go", "order_handlers.go", "audit_handlers.go", "zone_handlers.go", "place_handlers.go", "device_handlers.go", "tariff_handlers.go", "discount_handlers.go"} {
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
		t.Fatalf("OpenAPI differs from actual CRUD/financial routes:\nregistered=%v\ndocumented=%v", registered, documented)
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
		{"Zone", zoneResponse{}}, {"Place", placeResponse{}}, {"Device", deviceResponse{}},
		{"Tariff", tariffResponse{}}, {"Discount", discountResponse{}},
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
	for _, schema := range []string{"CreateUser", "UpdateUser", "TopUpRequest", "CreateProduct", "UpdateProduct", "RestockRequest", "CreateOrder", "UpdateOrder", "PayOrderRequest", "CreateZone", "UpdateZone", "CreatePlace", "UpdatePlace", "CreateDevice", "UpdateDevice", "CreateTariff", "UpdateTariff", "CreateDiscount", "UpdateDiscount"} {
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

func TestOpenAPIPricingDescribesExactMoneyNullableScopeAndHistoryConflicts(t *testing.T) {
	doc := docsTestDocument(t)
	components := doc["components"].(map[string]any)
	schemas := components["schemas"].(map[string]any)
	for _, tc := range []struct {
		name     string
		required []any
	}{
		{"Tariff", []any{"zone_id", "name", "duration_minutes", "price"}},
		{"Discount", []any{"name", "code", "discount_type", "value", "valid_from"}},
	} {
		create := schemas["Create"+tc.name].(map[string]any)
		patch := schemas["Update"+tc.name].(map[string]any)
		if !reflect.DeepEqual(create["required"], tc.required) || patch["minProperties"] != float64(1) {
			t.Fatalf("pricing required/partial fields mismatch for %s", tc.name)
		}
		for _, object := range []map[string]any{create, patch} {
			for name, raw := range object["properties"].(map[string]any) {
				property := raw.(map[string]any)
				wantNullable := tc.name == "Discount" && (name == "zone_id" || name == "max_discount_amount" || name == "min_duration_minutes" || name == "valid_to")
				if (property["nullable"] == true) != wantNullable {
					t.Fatalf("wrong nullable pricing field %s.%s", tc.name, name)
				}
			}
		}
		if create["properties"].(map[string]any)["is_active"].(map[string]any)["default"] != true ||
			patch["properties"].(map[string]any)["is_active"].(map[string]any)["default"] != nil {
			t.Fatalf("pricing create/PATCH activity defaults mismatch for %s", tc.name)
		}
	}
	price := schemas["CreateTariff"].(map[string]any)["properties"].(map[string]any)["price"].(map[string]any)
	if price["type"] != "number" || price["minimum"] != 0.01 || price["multipleOf"] != 0.01 ||
		!strings.Contains(price["description"].(string), "exponent") {
		t.Fatal("pricing API must document numeric exact-cent input and lexical precision rules")
	}
	filter := components["parameters"].(map[string]any)["DiscountZoneFilter"].(map[string]any)
	if !strings.Contains(filter["description"].(string), "global") {
		t.Fatal("discount zone filtering must explicitly include global discounts")
	}
	paths := doc["paths"].(map[string]any)
	for _, collection := range []string{"tariffs", "discounts"} {
		post := paths["/api/"+collection].(map[string]any)["post"].(map[string]any)
		if post["responses"].(map[string]any)["201"].(map[string]any)["headers"].(map[string]any)["Location"] == nil {
			t.Fatalf("pricing creation must have Location: %s", collection)
		}
		item := paths["/api/"+collection+"/{id}"].(map[string]any)
		for _, method := range []string{"patch", "delete"} {
			if item[method].(map[string]any)["responses"].(map[string]any)["409"] == nil {
				t.Fatalf("pricing %s must document historical/unique conflicts", method)
			}
		}
		if item["delete"].(map[string]any)["responses"].(map[string]any)["204"].(map[string]any)["content"] != nil {
			t.Fatal("successful pricing deletion must have no response body")
		}
	}
}

func TestOpenAPIDevicesDescribeNullableFieldsRangesAndMovement(t *testing.T) {
	doc := docsTestDocument(t)
	components := doc["components"].(map[string]any)
	schemas := components["schemas"].(map[string]any)
	create := schemas["CreateDevice"].(map[string]any)
	patch := schemas["UpdateDevice"].(map[string]any)
	if !reflect.DeepEqual(create["required"], []any{"place_id", "cpu", "gpu", "ram_gb"}) || patch["minProperties"] != float64(1) {
		t.Fatal("equipment creation needs installation/CPU/GPU/RAM; PATCH needs at least one field")
	}
	for _, schema := range []map[string]any{create, patch} {
		properties := schema["properties"].(map[string]any)
		for name, raw := range properties {
			property := raw.(map[string]any)
			wantNullable := name == "inventory_code" || name == "storage_gb" || name == "operating_system"
			if (property["nullable"] == true) != wantNullable {
				t.Fatalf("wrong equipment nullability for %s", name)
			}
		}
		if properties["ram_gb"].(map[string]any)["maximum"] != float64(32767) ||
			properties["storage_gb"].(map[string]any)["maximum"] != float64(2147483647) {
			t.Fatal("equipment RAM/storage must fit PostgreSQL SMALLINT/INTEGER")
		}
	}
	createProperties := create["properties"].(map[string]any)
	if createProperties["status"].(map[string]any)["default"] != "working" {
		t.Fatal("equipment creation must document the working default")
	}
	status := schemas["DeviceStatus"].(map[string]any)
	if !reflect.DeepEqual(status["enum"], []any{"working", "maintenance", "retired"}) || status["default"] != nil || status["nullable"] == true {
		t.Fatal("equipment status enum/PATCH default/nullability mismatch")
	}
	paths := doc["paths"].(map[string]any)
	collection := paths["/api/devices"].(map[string]any)
	list := collection["get"].(map[string]any)
	if !reflect.DeepEqual(list["parameters"], []any{
		map[string]any{"$ref": "#/components/parameters/Limit"},
		map[string]any{"$ref": "#/components/parameters/Offset"},
		map[string]any{"$ref": "#/components/parameters/DevicePlaceFilter"},
		map[string]any{"$ref": "#/components/parameters/DeviceStatusFilter"},
	}) {
		t.Fatal("equipment list must document pagination and both filters")
	}
	created := collection["post"].(map[string]any)["responses"].(map[string]any)["201"].(map[string]any)
	if created["headers"].(map[string]any)["Location"] == nil {
		t.Fatal("equipment creation must document its Location header")
	}
	item := paths["/api/devices/{id}"].(map[string]any)
	for _, method := range []string{"patch", "delete"} {
		if item[method].(map[string]any)["responses"].(map[string]any)["409"] == nil {
			t.Fatalf("equipment %s must document gaming/concurrent conflicts", method)
		}
	}
	removed := item["delete"].(map[string]any)["responses"].(map[string]any)["204"].(map[string]any)
	if removed["content"] != nil {
		t.Fatal("successful equipment deletion must have no response body")
	}
}

func TestOpenAPIZonesDescribeNullableDescriptionAndPartialUpdates(t *testing.T) {
	doc := docsTestDocument(t)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	create := schemas["CreateZone"].(map[string]any)
	patch := schemas["UpdateZone"].(map[string]any)
	if !reflect.DeepEqual(create["required"], []any{"name"}) || patch["minProperties"] != float64(1) {
		t.Fatal("zone creation needs a name and PATCH needs at least one field")
	}
	for _, schema := range []map[string]any{create, patch} {
		properties := schema["properties"].(map[string]any)
		if properties["description"].(map[string]any)["nullable"] != true ||
			properties["name"].(map[string]any)["nullable"] == true ||
			properties["is_active"].(map[string]any)["nullable"] == true {
			t.Fatal("only zone description may be explicitly null")
		}
	}
	createActive := create["properties"].(map[string]any)["is_active"].(map[string]any)
	patchActive := patch["properties"].(map[string]any)["is_active"].(map[string]any)
	if createActive["default"] != true || patchActive["default"] != nil {
		t.Fatal("zone creation defaults active=true; PATCH omission preserves existing value")
	}
	paths := doc["paths"].(map[string]any)
	post := paths["/api/zones"].(map[string]any)["post"].(map[string]any)
	created := post["responses"].(map[string]any)["201"].(map[string]any)
	if created["headers"].(map[string]any)["Location"] == nil {
		t.Fatal("zone creation must document its Location header")
	}
	remove := paths["/api/zones/{id}"].(map[string]any)["delete"].(map[string]any)
	responses := remove["responses"].(map[string]any)
	if responses["409"] == nil || responses["204"].(map[string]any)["content"] != nil {
		t.Fatal("zone deletion must document reference conflicts and an empty success body")
	}
}

func TestOpenAPIPlacesDescribeStatusesFiltersAndPartialUpdates(t *testing.T) {
	doc := docsTestDocument(t)
	components := doc["components"].(map[string]any)
	schemas := components["schemas"].(map[string]any)
	create := schemas["CreatePlace"].(map[string]any)
	patch := schemas["UpdatePlace"].(map[string]any)
	if !reflect.DeepEqual(create["required"], []any{"zone_id", "place_number"}) || patch["minProperties"] != float64(1) {
		t.Fatal("place creation needs zone/number; PATCH needs at least one field")
	}
	createProperties := create["properties"].(map[string]any)
	if createProperties["status"].(map[string]any)["default"] != "active" {
		t.Fatal("place creation must document default status active")
	}
	if createProperties["place_number"].(map[string]any)["maximum"] != float64(2147483647) {
		t.Fatal("place number must fit PostgreSQL INTEGER")
	}
	for _, schema := range []map[string]any{create, patch} {
		for _, raw := range schema["properties"].(map[string]any) {
			property := raw.(map[string]any)
			if property["nullable"] == true {
				t.Fatal("place request fields cannot be null")
			}
		}
	}
	status := schemas["PlaceStatus"].(map[string]any)
	if !reflect.DeepEqual(status["enum"], []any{"active", "maintenance", "retired"}) || status["default"] != nil || status["nullable"] == true {
		t.Fatal("place status enum/PATCH default/nullability mismatch")
	}
	paths := doc["paths"].(map[string]any)
	collection := paths["/api/places"].(map[string]any)
	list := collection["get"].(map[string]any)
	if !reflect.DeepEqual(list["parameters"], []any{
		map[string]any{"$ref": "#/components/parameters/Limit"},
		map[string]any{"$ref": "#/components/parameters/Offset"},
		map[string]any{"$ref": "#/components/parameters/PlaceZoneFilter"},
		map[string]any{"$ref": "#/components/parameters/PlaceStatusFilter"},
	}) {
		t.Fatal("place list must document pagination and both filters")
	}
	created := collection["post"].(map[string]any)["responses"].(map[string]any)["201"].(map[string]any)
	if created["headers"].(map[string]any)["Location"] == nil {
		t.Fatal("place creation must document its Location header")
	}
	item := paths["/api/places/{id}"].(map[string]any)
	for _, method := range []string{"patch", "delete"} {
		if item[method].(map[string]any)["responses"].(map[string]any)["409"] == nil {
			t.Fatalf("place %s must document state/history/reference conflicts", method)
		}
	}
	removed := item["delete"].(map[string]any)["responses"].(map[string]any)["204"].(map[string]any)
	if removed["content"] != nil {
		t.Fatal("successful place deletion must have no response body")
	}
}
