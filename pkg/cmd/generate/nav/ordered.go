package nav

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// object is a JSON object that remembers its key order,
// so rewriting a config file doesn't reshuffle it.
type object struct {
	keys   []string
	values map[string]any
}

// array is a JSON array. It remembers whether the source wrote it on one line,
// so rewriting a config file doesn't reformat arrays nobody changed.
type array struct {
	items  []any
	inline bool
}

func (o *object) get(key string) (any, bool) {
	v, ok := o.values[key]

	return v, ok
}

// parseJSON decodes JSON into objects, []any, and scalar values.
func parseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	value, err := parseValue(dec, data)
	if err != nil {
		return nil, err
	}

	if _, err = dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after top-level value")
	}

	return value, nil
}

func parseValue(dec *json.Decoder, data []byte) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}

	switch tok {
	case json.Delim('['):
		return parseArray(dec, data)
	case json.Delim('{'):
		return parseObject(dec, data)
	default:
		return tok, nil
	}
}

func parseArray(dec *json.Decoder, data []byte) (*array, error) {
	start := dec.InputOffset()
	items := []any{}

	for dec.More() {
		item, err := parseValue(dec, data)
		if err != nil {
			return nil, err
		}

		items = append(items, item)
	}

	if _, err := dec.Token(); err != nil {
		return nil, err
	}

	inline := len(items) > 0 && !bytes.Contains(data[start:dec.InputOffset()], []byte("\n"))

	return &array{items: items, inline: inline}, nil
}

func parseObject(dec *json.Decoder, data []byte) (*object, error) {
	obj := &object{values: map[string]any{}}

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}

		key, _ := keyTok.(string)

		val, err := parseValue(dec, data)
		if err != nil {
			return nil, err
		}

		if _, seen := obj.values[key]; !seen {
			obj.keys = append(obj.keys, key)
		}

		obj.values[key] = val
	}

	_, err := dec.Token()

	return obj, err
}

// marshalJSON encodes a parsed value with two-space indentation,
// the format used in the docs config files, and a trailing newline.
func marshalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer

	if err := writeValue(&buf, value, 0); err != nil {
		return nil, err
	}

	buf.WriteByte('\n')

	return buf.Bytes(), nil
}

func writeValue(buf *bytes.Buffer, value any, depth int) error {
	switch v := value.(type) {
	case *object:
		return writeObject(buf, v, depth)
	case *array:
		return writeArray(buf, v, depth)
	default:
		return writeScalar(buf, v)
	}
}

func writeObject(buf *bytes.Buffer, obj *object, depth int) error {
	if len(obj.keys) == 0 {
		buf.WriteString("{}")

		return nil
	}

	indent := strings.Repeat("  ", depth+1)

	buf.WriteString("{\n")

	for i, key := range obj.keys {
		buf.WriteString(indent)

		if err := writeScalar(buf, key); err != nil {
			return err
		}

		buf.WriteString(": ")

		if err := writeValue(buf, obj.values[key], depth+1); err != nil {
			return err
		}

		writeSeparator(buf, i < len(obj.keys)-1)
	}

	buf.WriteString(strings.Repeat("  ", depth) + "}")

	return nil
}

func writeArray(buf *bytes.Buffer, list *array, depth int) error {
	if len(list.items) == 0 {
		buf.WriteString("[]")

		return nil
	}

	if list.inline {
		buf.WriteByte('[')

		for i, item := range list.items {
			if err := writeValue(buf, item, depth+1); err != nil {
				return err
			}

			if i < len(list.items)-1 {
				buf.WriteString(", ")
			}
		}

		buf.WriteByte(']')

		return nil
	}

	indent := strings.Repeat("  ", depth+1)

	buf.WriteString("[\n")

	for i, item := range list.items {
		buf.WriteString(indent)

		if err := writeValue(buf, item, depth+1); err != nil {
			return err
		}

		writeSeparator(buf, i < len(list.items)-1)
	}

	buf.WriteString(strings.Repeat("  ", depth) + "]")

	return nil
}

// writeSeparator ends a multi-line element with a comma, if more follow, and a newline.
func writeSeparator(buf *bytes.Buffer, more bool) {
	if more {
		buf.WriteByte(',')
	}

	buf.WriteByte('\n')
}

func writeScalar(buf *bytes.Buffer, value any) error {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(value); err != nil {
		return err
	}

	// Encode appends a newline.
	buf.Truncate(buf.Len() - 1)

	return nil
}
