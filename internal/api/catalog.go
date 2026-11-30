package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"myproject/internal/api/httpx"
	"myproject/internal/money"
)

type collection struct {
	table, id, search string
	sorts             []string
	filters           []string
}

type catalog struct {
	collection
	required []string
	optional []string
}

var catalogs = map[string]catalog{
	"users": {collection{"users", "user_id", "username", []string{"username", "email"}, []string{"status"}},
		[]string{"username", "email"}, []string{"status"}},
	"zones": {collection{"zones", "zone_id", "name", []string{"name"}, []string{"is_active"}},
		[]string{"name"}, []string{"description", "is_active"}},
	"places": {collection{"places", "place_id", "", []string{"place_number"}, []string{"zone_id", "status"}},
		[]string{"zone_id", "place_number"}, []string{"status"}},
	"devices": {collection{"devices", "device_id", "inventory_code", []string{"inventory_code", "ram_gb"}, []string{"place_id", "status"}},
		[]string{"place_id", "inventory_code", "cpu", "gpu", "ram_gb"}, []string{"storage_gb", "operating_system", "status"}},
	"tariffs": {collection{"tariffs", "tariff_id", "name", []string{"name", "price", "duration_minutes"}, []string{"zone_id", "is_active"}},
		[]string{"zone_id", "name", "duration_minutes", "price"}, []string{"is_active"}},
	"products": {collection{"products", "product_id", "name", []string{"name", "price", "stock_quantity"}, []string{"category", "is_active"}},
		[]string{"sku", "name", "category", "price"}, []string{"description", "stock_quantity", "is_active"}},
}

func (s server) catalogRoutes(mux *http.ServeMux, name string, c catalog) {
	path := "/api/" + name
	s.collectionRoutes(mux, path, c.collection)
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		s.saveCatalog(w, r, c, nil)
	})
	mux.HandleFunc("PATCH "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := httpx.ID(w, r, name); ok {
			s.saveCatalog(w, r, c, &id)
		}
	})
	mux.HandleFunc("DELETE "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := httpx.ID(w, r, name); ok {
			query := "DELETE FROM " + c.table + " AS t WHERE " + c.id + "=$1 RETURNING to_jsonb(t)"
			if c.table == "places" {
				query = "SELECT to_jsonb(t) FROM write_place($1,NULL) t"
			}
			s.one(w, r, http.StatusNoContent, query, id)
		}
	})
}

func (s server) saveCatalog(w http.ResponseWriter, r *http.Request, c catalog, id *int64) {
	var values map[string]json.RawMessage
	err := httpx.DecodeObject(w, r, &values)
	check := func(name string, value json.RawMessage) error {
		if !slices.Contains(c.required, name) && !slices.Contains(c.optional, name) {
			return fmt.Errorf("unknown field %q", name)
		}
		if id != nil && name == "zone_id" {
			return fmt.Errorf("zone_id is fixed after creation")
		}
		if id != nil && name == "stock_quantity" {
			return fmt.Errorf("use the stock endpoint")
		}
		if !validField(name, value) {
			return fmt.Errorf("invalid value for %q", name)
		}
		return nil
	}
	if err == nil {
		for name, value := range values {
			if err = check(name, value); err != nil {
				break
			}
		}
	}
	if err == nil && id == nil {
		for _, name := range c.required {
			if _, present := values[name]; !present {
				err = fmt.Errorf("missing field %q", name)
				break
			}
		}
	}
	if err != nil || len(values) == 0 {
		if err == nil {
			err = fmt.Errorf("provide fields to change")
		}
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	status := http.StatusCreated
	if id != nil {
		status = http.StatusOK
	}
	if c.table == "places" {
		s.one(w, r, status, "SELECT to_jsonb(t) FROM write_place($1,$2) t", id, values)
		return
	}

	columns := make([]string, 0, len(values))
	for name := range values {
		columns = append(columns, name)
	}
	slices.Sort(columns)
	names := strings.Join(columns, ",")
	if id == nil {
		query := "INSERT INTO " + c.table + " AS t (" + names + ") SELECT " + names +
			" FROM jsonb_populate_record(NULL::" + c.table + ",$1) RETURNING to_jsonb(t)"
		s.one(w, r, status, query, values)
		return
	}
	assignments := make([]string, 0, len(columns))
	for _, name := range columns {
		assignments = append(assignments, name+"=v."+name)
	}
	query := "UPDATE " + c.table + " AS t SET " + strings.Join(assignments, ",") +
		" FROM jsonb_populate_record(NULL::" + c.table + ",$1) AS v WHERE t." + c.id + "=$2 RETURNING to_jsonb(t)"
	s.one(w, r, status, query, values, *id)
}

func validField(name string, value json.RawMessage) bool {
	if string(value) == "null" {
		return name == "storage_gb" || name == "operating_system"
	}
	switch name {
	case "zone_id", "place_id", "place_number", "ram_gb", "storage_gb", "duration_minutes", "stock_quantity":
		var n int64
		return json.Unmarshal(value, &n) == nil && n >= 0 && (n > 0 || name == "stock_quantity")
	case "price":
		_, err := money.ParseCents(string(value))
		return err == nil
	case "is_active":
		var active bool
		return json.Unmarshal(value, &active) == nil
	default:
		var text string
		return json.Unmarshal(value, &text) == nil
	}
}

func (s server) collectionRoutes(mux *http.ServeMux, path string, c collection) {
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		s.list(w, r, c)
	})
	mux.HandleFunc("GET "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := httpx.ID(w, r, c.table); ok {
			query := "SELECT to_jsonb(t) FROM " + c.table + " t WHERE " + c.id + "=$1"
			if c.table == "food_orders" {
				query = orderDetails + " WHERE o.order_id=$1"
			}
			s.one(w, r, http.StatusOK, query, id)
		}
	})
}

func uniqueParams(values url.Values, allowed ...string) error {
	for key, list := range values {
		if !slices.Contains(allowed, key) || len(list) != 1 || list[0] == "" {
			return fmt.Errorf("invalid query parameter %q", key)
		}
	}
	return nil
}

func (s server) list(w http.ResponseWriter, r *http.Request, c collection) {
	q, limit, offset, err := httpx.ListParams(r)
	allowed := append([]string{"limit", "offset", "sort", "direction"}, c.filters...)
	if c.search != "" {
		allowed = append(allowed, "q")
	}
	if err == nil {
		err = uniqueParams(q, allowed...)
	}
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	column, direction := q.Get("sort"), q.Get("direction")
	if column == "" {
		column = c.id
	}
	if direction == "" {
		direction = "asc"
	}
	if (column != c.id && !slices.Contains(c.sorts, column)) || (direction != "asc" && direction != "desc") {
		httpx.Error(w, http.StatusBadRequest, "invalid sort or direction")
		return
	}

	args := []any{limit, offset}
	clauses := []string{"true"}
	for _, field := range c.filters {
		value := q.Get(field)
		if value == "" {
			continue
		}
		var arg any = value
		switch {
		case strings.HasSuffix(field, "_id"):
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id <= 0 {
				httpx.Error(w, http.StatusBadRequest, "invalid "+field)
				return
			}
			arg = id
		case field == "is_active":
			if value != "true" && value != "false" {
				httpx.Error(w, http.StatusBadRequest, "invalid "+field)
				return
			}
			arg = value == "true"
		}
		args = append(args, arg)
		clauses = append(clauses, fmt.Sprintf("%s=$%d", field, len(args)))
	}
	if value := q.Get("q"); value != "" {
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("strpos(lower(%s), lower($%d)) > 0", c.search, len(args)))
	}
	s.many(w, r, "SELECT to_jsonb(t) FROM "+c.table+" t WHERE "+strings.Join(clauses, " AND ")+
		" ORDER BY "+column+" "+direction+","+c.id+" LIMIT $1 OFFSET $2", args...)
}
