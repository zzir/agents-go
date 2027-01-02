package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// Read a single JSON object. Inspect tokens before unmarshalling so duplicate
// keys cannot disappear into a map or the last assignment to a struct field.
func decodeObject(c *gin.Context, dst any, required ...string) error {
	return readObject(c, dst, false, required...)
}

func readObject(c *gin.Context, dst any, optional bool, required ...string) error {
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return err
	}
	if optional && len(data) == 0 {
		return nil
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return errors.New("expected a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := checkJSON(dec, 0, reflect.TypeOf(dst), false); err != nil {
		return err
	}
	dec = json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after JSON object")
	}
	if len(required) > 0 {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(data, &keys); err != nil {
			return err
		}
		for _, key := range required {
			if _, ok := keys[key]; !ok {
				return fmt.Errorf("%s is required", key)
			}
		}
	}
	return nil
}

// encoding/json also accepts case-insensitive aliases, even when unknown
// fields are disabled. Only declared object keys get a fixed spelling.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type)
	for _, f := range reflect.VisibleFields(t) {
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || key == "-" || f.Anonymous && key == "" {
			continue
		}
		if key == "" {
			key = f.Name
		}
		fields[key] = f.Type
	}
	return fields
}

func checkJSON(dec *json.Decoder, depth int, t reflect.Type, nullable bool) error {
	if depth > 128 {
		return errors.New("JSON nesting too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil && t != nil && t.Kind() != reflect.Interface && !nullable {
		return errors.New("unexpected null")
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	var fields map[string]reflect.Type
	var elem reflect.Type
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t != nil && t != reflect.TypeFor[json.RawMessage]() {
		switch t.Kind() {
		case reflect.Struct:
			fields = jsonFields(t)
		case reflect.Map, reflect.Slice, reflect.Array:
			elem = t.Elem()
		}
	}
	var seen map[string]bool
	if delim == '{' {
		seen = make(map[string]bool)
	}
	for dec.More() {
		child, allowNull := elem, false
		if seen != nil {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			k, ok := key.(string)
			if !ok || seen[k] {
				return errors.New("invalid or duplicate JSON key")
			}
			seen[k] = true
			if fields != nil {
				child = fields[k]
				if child == nil {
					return fmt.Errorf("unknown field %q", k)
				}
				allowNull = k == "skills" && (t == reflect.TypeFor[AgentInput]() || t == reflect.TypeFor[agentCreate]())
			}
		}
		if err := checkJSON(dec, depth+1, child, allowNull); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}
