package sales

import (
	"myproject/internal/api/httpx"
	"myproject/internal/di"
)

func Register(mux httpx.Routes, container *di.Container) {
	user := userHandlers{container: container}
	mux.HandleFunc("POST /api/users", user.create)
	mux.HandleFunc("GET /api/users", user.list)
	mux.HandleFunc("GET /api/users/{id}", user.get)
	mux.HandleFunc("PATCH /api/users/{id}", user.update)
	mux.HandleFunc("DELETE /api/users/{id}", user.delete)
	mux.HandleFunc("GET /api/users/{id}/balance", user.balance)
	mux.HandleFunc("GET /api/users/{id}/transactions", user.transactions)
	mux.HandleFunc("POST /api/users/{id}/balance/topups", user.topUp)

	// Method-independent fallbacks preserve the JSON error format for 405s.
	mux.HandleFunc("/api/users", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/users/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))
	mux.HandleFunc("/api/users/{id}/balance", httpx.MethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/users/{id}/transactions", httpx.MethodNotAllowed("GET, HEAD"))
	mux.HandleFunc("/api/users/{id}/balance/topups", httpx.MethodNotAllowed("POST"))

	product := productHandlers{container: container}
	mux.HandleFunc("POST /api/products", product.create)
	mux.HandleFunc("GET /api/products", product.list)
	mux.HandleFunc("GET /api/products/{id}", product.get)
	mux.HandleFunc("PATCH /api/products/{id}", product.update)
	mux.HandleFunc("DELETE /api/products/{id}", product.delete)
	mux.HandleFunc("POST /api/products/{id}/stock", product.restock)
	mux.HandleFunc("/api/products", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/products/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))
	mux.HandleFunc("/api/products/{id}/stock", httpx.MethodNotAllowed("POST"))

	order := orderHandlers{container: container}
	mux.HandleFunc("POST /api/orders", order.create)
	mux.HandleFunc("GET /api/orders", order.list)
	mux.HandleFunc("GET /api/orders/{id}", order.get)
	mux.HandleFunc("PATCH /api/orders/{id}", order.update)
	mux.HandleFunc("DELETE /api/orders/{id}", order.cancel)
	mux.HandleFunc("POST /api/orders/{id}/pay", order.pay)
	mux.HandleFunc("GET /api/users/{id}/orders", order.userOrders)
	mux.HandleFunc("/api/orders", httpx.MethodNotAllowed("GET, HEAD, POST"))
	mux.HandleFunc("/api/orders/{id}", httpx.MethodNotAllowed("DELETE, GET, HEAD, PATCH"))
	mux.HandleFunc("/api/orders/{id}/pay", httpx.MethodNotAllowed("POST"))
	mux.HandleFunc("/api/users/{id}/orders", httpx.MethodNotAllowed("GET, HEAD"))
}
