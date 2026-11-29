package httpx

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
)

func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("failed to encode response: %v", err)
	}
}

func Error(w http.ResponseWriter, status int, message string) {
	JSON(w, status, map[string]string{"error": message})
}

func MethodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", allow)
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Routes is the registration method shared by the server and the OpenAPI contract test.
type Routes interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}

// ErrorStatuses lists public domain errors in matching order. Unknown errors and
// private database details are logged server-side, never returned to the client.
type ErrorStatuses []struct {
	Public error
	Status int
}

func (known ErrorStatuses) Write(w http.ResponseWriter, err error) {
	for _, e := range known {
		if errors.Is(err, e.Public) {
			if e.Status == http.StatusServiceUnavailable {
				w.Header().Set("Retry-After", "1")
			}
			Error(w, e.Status, e.Public.Error())
			return
		}
	}
	log.Printf("API operation failed: %v", err)
	Error(w, http.StatusInternalServerError, "internal server error")
}
