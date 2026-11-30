package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"myproject/internal/api/httpx"
)

const orderDetails = `SELECT to_jsonb(o) || jsonb_build_object(
    'total',v.total,'items',coalesce((SELECT jsonb_agg(to_jsonb(i) ORDER BY i.order_item_id)
      FROM order_items i WHERE i.order_id=o.order_id),'[]'::jsonb))
    FROM food_orders o JOIN v_order_totals v USING(order_id)`

type bookingInput struct {
	UserID   int64  `json:"user_id"`
	PlaceID  int64  `json:"place_id"`
	StartsAt string `json:"starts_at"`
	EndsAt   string `json:"ends_at"`
	Note     string `json:"note"`
}

type sessionInput struct {
	UserID        int64  `json:"user_id"`
	PlaceID       int64  `json:"place_id"`
	TariffID      int64  `json:"tariff_id"`
	ReservationID *int64 `json:"reservation_id"`
	Method        string `json:"method"`
}

type orderItem struct {
	ProductID int64 `json:"product_id"`
	Quantity  int32 `json:"quantity"`
}

type orderInput struct {
	UserID    int64       `json:"user_id"`
	SessionID *int64      `json:"session_id"`
	Note      string      `json:"note"`
	Items     []orderItem `json:"items"`
}

func (s server) businessRoutes(mux *http.ServeMux) {
	s.collectionRoutes(mux, "/api/reservations", collection{"reservations", "reservation_id", "",
		[]string{"starts_at"}, []string{"user_id", "place_id", "status"}})
	s.collectionRoutes(mux, "/api/sessions", collection{"sessions", "session_id", "",
		[]string{"started_at", "total_price"}, []string{"user_id", "place_id", "status"}})
	s.collectionRoutes(mux, "/api/orders", collection{"food_orders", "order_id", "",
		[]string{"created_at"}, []string{"user_id", "session_id", "status"}})
	s.collectionRoutes(mux, "/api/payments", collection{"payments", "payment_id", "",
		[]string{"paid_at", "amount"}, []string{"user_id", "session_id", "order_id", "method"}})
	mux.HandleFunc("GET /api/places/available", s.availability)
	mux.HandleFunc("GET /api/pricing-rules", func(w http.ResponseWriter, r *http.Request) {
		s.many(w, r, "SELECT to_jsonb(t) FROM pricing_rules t ORDER BY rule_code")
	})
	mux.HandleFunc("GET /api/session-price", s.sessionPrice)
	mux.HandleFunc("POST /api/reservations", s.book)
	s.action(mux, "POST /api/reservations/{id}/confirm", "SELECT to_jsonb(t) FROM change_booking($1,'confirmed') t")
	s.action(mux, "POST /api/reservations/{id}/cancel", "SELECT to_jsonb(t) FROM change_booking($1,'cancelled') t")
	mux.HandleFunc("POST /api/sessions", s.start)
	s.action(mux, "POST /api/sessions/{id}/complete", "SELECT to_jsonb(t) FROM finish_session($1) t")
	mux.HandleFunc("POST /api/orders", s.createOrder)
	s.action(mux, "DELETE /api/orders/{id}", "SELECT to_jsonb(t) FROM cancel_order($1) t")
	mux.HandleFunc("POST /api/orders/{id}/pay", s.pay)
	mux.HandleFunc("POST /api/products/{id}/stock", s.restock)
}

func (s server) action(mux *http.ServeMux, route, query string) {
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		if id, ok := httpx.ID(w, r, "record"); ok {
			s.one(w, r, http.StatusOK, query, id)
		}
	})
}

func decode(w http.ResponseWriter, r *http.Request, input any) bool {
	err := httpx.DecodeObject(w, r, input)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
	}
	return err == nil
}

func (s server) book(w http.ResponseWriter, r *http.Request) {
	var in bookingInput
	if !decode(w, r, &in) {
		return
	}
	start, end, err := interval(in.StartsAt, in.EndsAt, 24*time.Hour)
	if in.UserID <= 0 || in.PlaceID <= 0 || err != nil {
		httpx.Error(w, http.StatusBadRequest, "provide positive user/place IDs and a booking interval up to 24 hours")
		return
	}
	s.one(w, r, http.StatusCreated, "SELECT to_jsonb(t) FROM book_place($1,$2,$3,$4,$5) t",
		in.UserID, in.PlaceID, start, end, in.Note)
}

func paymentMethod(method string) bool { return method == "cash" || method == "card" }

func (s server) start(w http.ResponseWriter, r *http.Request) {
	var in sessionInput
	if !decode(w, r, &in) {
		return
	}
	if in.UserID <= 0 || in.PlaceID <= 0 || in.TariffID <= 0 ||
		(in.ReservationID != nil && *in.ReservationID <= 0) || !paymentMethod(in.Method) {
		httpx.Error(w, http.StatusBadRequest, "provide positive IDs and a cash or card method")
		return
	}
	s.one(w, r, http.StatusCreated, "SELECT to_jsonb(t) FROM start_session($1,$2,$3,$4,$5) t",
		in.UserID, in.PlaceID, in.TariffID, in.ReservationID, in.Method)
}

func (s server) createOrder(w http.ResponseWriter, r *http.Request) {
	var in orderInput
	if !decode(w, r, &in) {
		return
	}
	if in.UserID <= 0 || (in.SessionID != nil && *in.SessionID <= 0) || len(in.Items) < 1 || len(in.Items) > 50 {
		httpx.Error(w, http.StatusBadRequest, "provide a positive user ID and 1 to 50 items")
		return
	}
	for _, item := range in.Items {
		if item.ProductID <= 0 || item.Quantity <= 0 {
			httpx.Error(w, http.StatusBadRequest, "product IDs and quantities must be positive")
			return
		}
	}
	s.one(w, r, http.StatusCreated, "SELECT to_jsonb(t) FROM create_order($1,$2,$3,$4) t",
		in.UserID, in.SessionID, in.Note, in.Items)
}

func (s server) pay(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "order")
	if !ok {
		return
	}
	var in struct {
		Method string `json:"method"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !paymentMethod(in.Method) {
		httpx.Error(w, http.StatusBadRequest, "payment method must be cash or card")
		return
	}
	s.one(w, r, http.StatusOK, "SELECT to_jsonb(t) FROM pay_order($1,$2) t", id, in.Method)
}

func (s server) restock(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.ID(w, r, "product")
	if !ok {
		return
	}
	var in struct {
		Quantity int32 `json:"quantity"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Quantity <= 0 {
		httpx.Error(w, http.StatusBadRequest, "quantity must be positive")
		return
	}
	s.one(w, r, http.StatusOK, "SELECT to_jsonb(t) FROM restock_product($1,$2) t", id, in.Quantity)
}

func positiveQueryID(q url.Values, name string) (int64, error) {
	id, err := strconv.ParseInt(q.Get(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid " + name)
	}
	return id, nil
}

func interval(from, to string, maximum time.Duration) (time.Time, time.Time, error) {
	start, startErr := httpx.ParseTimestamp(from)
	end, endErr := httpx.ParseTimestamp(to)
	if startErr != nil || endErr != nil || !end.After(start) || end.Sub(start) > maximum {
		return time.Time{}, time.Time{}, errors.New("invalid RFC3339 interval")
	}
	return start, end, nil
}

func (s server) availability(w http.ResponseWriter, r *http.Request) {
	q, limit, offset, err := httpx.ListParams(r)
	if err == nil {
		err = uniqueParams(q, "starts_at", "ends_at", "zone_id", "limit", "offset")
	}
	start, end, intervalErr := interval(q.Get("starts_at"), q.Get("ends_at"), 24*time.Hour)
	var zone *int64
	if err == nil && q.Has("zone_id") {
		n, parseErr := positiveQueryID(q, "zone_id")
		zone, err = &n, parseErr
	}
	if err != nil || intervalErr != nil {
		httpx.Error(w, http.StatusBadRequest, "provide a valid availability interval and filters")
		return
	}
	s.many(w, r, `SELECT to_jsonb(p) FROM find_available_places($1,$2) p
        WHERE $3::bigint IS NULL OR p.zone_id=$3
        ORDER BY p.zone_id,p.place_number,p.place_id LIMIT $4 OFFSET $5`, start, end, zone, limit, offset)
}

func (s server) sessionPrice(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err == nil {
		err = uniqueParams(q, "place_id", "tariff_id", "starts_at")
	}
	place, e1 := positiveQueryID(q, "place_id")
	tariff, e2 := positiveQueryID(q, "tariff_id")
	start, e3 := httpx.ParseTimestamp(q.Get("starts_at"))
	if err != nil || e1 != nil || e2 != nil || e3 != nil {
		httpx.Error(w, http.StatusBadRequest, "provide a place_id, tariff_id and RFC3339 starts_at")
		return
	}
	s.one(w, r, http.StatusOK, "SELECT to_jsonb(t) FROM calculate_session_price($1,$2,$3) t", place, tariff, start)
}
