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
	limit, offset, err := Pagination(query)
	return query, limit, offset, err
}

func Pagination(query url.Values) (int, int, error) {
	limit, err := pageValue(query, "limit", 50, 1, 100)
	if err != nil {
		return 0, 0, err
	}
	offset, err := pageValue(query, "offset", 0, 0, -1)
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

func pageValue(query url.Values, key string, fallback, minimum, maximum int) (int, error) {
	values, present := query[key]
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

func ActiveFilter(query url.Values) (*bool, error) {
	values, present := query["is_active"]
	if !present {
		return nil, nil
	}
	if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
		return nil, errors.New("provide is_active once as true or false")
	}
	active := values[0] == "true"
	return &active, nil
}

// time.Parse also accepts non-RFC3339 forms such as a comma before fractions and +24:00.
var timestampPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func ParseTimestamp(value string) (time.Time, error) {
	if !timestampPattern.MatchString(value) {
		return time.Time{}, errors.New("timestamp must use RFC3339 with a valid time zone")
	}
	return time.Parse(time.RFC3339Nano, value)
}

func ValidTimestamp(raw json.RawMessage) bool {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	_, err := ParseTimestamp(value)
	return err == nil
}
