package service

import (
	"strings"
	"unicode/utf8"
)

func validPagination(limit, offset int) bool {
	return limit >= 1 && limit <= 100 && offset >= 0
}

func validRequiredText(value string, maximum int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maximum && !strings.ContainsRune(value, '\x00')
}
