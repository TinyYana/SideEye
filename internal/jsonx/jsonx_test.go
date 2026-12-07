package jsonx

import (
	"strings"
	"testing"
)

func TestDecodeOne(t *testing.T) {
	type doc struct {
		A int `json:"a"`
	}
	ok := map[string]string{"plain": `{"a":1}`, "trailing whitespace": "{\"a\":1}\n\n"}
	for name, in := range ok {
		var d doc
		if err := DecodeOne(strings.NewReader(in), 64, &d); err != nil || d.A != 1 {
			t.Errorf("%s: %v %+v", name, err, d)
		}
	}
	bad := map[string]string{
		"second value":  `{"a":1}{"a":2}`,
		"trailing junk": `{"a":1} xyz`,
		"unknown field": `{"a":1,"b":2}`,
		"too big":       `{"a":1}` + strings.Repeat(" ", 64),
		"empty":         ``,
	}
	for name, in := range bad {
		var d doc
		if err := DecodeOne(strings.NewReader(in), 64, &d); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
