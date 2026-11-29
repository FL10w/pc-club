package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

func ListParams(r *http.Request) (url.Values, int, int, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, 0, 0, errors.New("invalid query string")
	}
	limit, offset, err := Pagination(r)
	return query, limit, offset, err
}

func Pagination(r *http.Request) (int, int, error) {
	limit, err := pageValue(r, "limit", 50, 1, 100)
	if err != nil {
		return 0, 0, err
	}
	offset, err := pageValue(r, "offset", 0, 0, -1)
	return limit, offset, err
}

func OptionalValue(query url.Values, key string) (*string, error) {
	values, present := query[key]
	if !present {
		return nil, nil
	}
	if len(values) != 1 {
		return nil, fmt.Errorf("provide %s once", key)
	}
	return &values[0], nil
}

func pageValue(r *http.Request, key string, fallback, minimum, maximum int) (int, error) {
	values, present := r.URL.Query()[key]
	if !present {
		return fallback, nil
	}
	if len(values) != 1 {
		return 0, fmt.Errorf("provide %s once", key)
	}
	value, err := strconv.Atoi(values[0])
	if err != nil || value < minimum || (maximum >= 0 && value > maximum) {
		return 0, fmt.Errorf("invalid %s", key)
	}
	return value, nil
}

func ActiveFilter(r *http.Request) (*bool, error) {
	values, present := r.URL.Query()["is_active"]
	if !present {
		return nil, nil
	}
	if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
		return nil, errors.New("provide is_active once as true or false")
	}
	active := values[0] == "true"
	return &active, nil
}

var timestampPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$`)

func ValidTimestamp(raw json.RawMessage) bool {
	var value string
	if json.Unmarshal(raw, &value) != nil || !timestampPattern.MatchString(value) {
		return false
	}
	if value[len(value)-1] != 'Z' {
		offset := value[len(value)-6:]
		hours, _ := strconv.Atoi(offset[1:3])
		minutes, _ := strconv.Atoi(offset[4:6])
		if hours > 23 || minutes > 59 {
			return false
		}
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}
