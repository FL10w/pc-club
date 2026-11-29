package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

func ID(w http.ResponseWriter, r *http.Request, resource string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		Error(w, http.StatusBadRequest, resource+" id must be a positive integer")
		return 0, false
	}
	return id, true
}

func DecodeObject(w http.ResponseWriter, r *http.Request, target any, resource, typeError string, check func(string, json.RawMessage) error) error {
	label := resource
	if label != "" {
		label += " "
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return errors.New("invalid or oversized " + label + "JSON body")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("JSON body must be an object")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("provide exactly one JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return errors.New("invalid " + label + "JSON object")
	}
	for name, value := range fields {
		if err := check(name, value); err != nil {
			return err
		}
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New(typeError)
	}
	return nil
}

func Decode(w http.ResponseWriter, r *http.Request, target any) error {
	return DecodeObject(w, r, target, "", "unknown user field or invalid field type", func(_ string, value json.RawMessage) error {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New("user fields cannot be null")
		}
		return nil
	})
}
