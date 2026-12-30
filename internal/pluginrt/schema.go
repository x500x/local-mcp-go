package pluginrt

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Schema represents a JSON Schema object with preserved field order (`x-order`) for UI form rendering.
type Schema struct {
	Type       string               `json:"type"`
	Properties map[string]*Property `json:"properties"`
	Order      []string             `json:"x-order"`
}

// Property describes a single typed setting field.
type Property struct {
	Type        string   `json:"type"` // boolean | integer | number | string
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Default     any      `json:"default"`
}

// SchemaOf builds a validated Schema and default value map from a Go settings struct.
func SchemaOf(v any) (*Schema, map[string]any) {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		panic(fmt.Sprintf("pluginrt: settings %T must be a struct", v))
	}
	s := &Schema{
		Type:       "object",
		Properties: map[string]*Property{},
	}
	defaults := map[string]any{}
	rt := rv.Type()
	for i := 0; i < rv.NumField(); i++ {
		f := rt.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		p := &Property{
			Title:       f.Tag.Get("title"),
			Description: f.Tag.Get("description"),
		}
		if p.Title == "" {
			p.Title = name
		}
		switch f.Type.Kind() {
		case reflect.Bool:
			p.Type, p.Default = "boolean", rv.Field(i).Bool()
		case reflect.Int, reflect.Int32, reflect.Int64:
			p.Type, p.Default = "integer", rv.Field(i).Int()
		case reflect.Float64:
			p.Type, p.Default = "number", rv.Field(i).Float()
		case reflect.String:
			p.Type, p.Default = "string", rv.Field(i).String()
		default:
			panic(fmt.Sprintf("pluginrt: unsupported setting field %s (%s)", name, f.Type))
		}
		if enumRaw := strings.TrimSpace(f.Tag.Get("enum")); enumRaw != "" {
			for _, item := range strings.Split(enumRaw, ",") {
				val, err := p.parseString(strings.TrimSpace(item))
				if err != nil {
					panic(fmt.Sprintf("pluginrt: setting %s enum %q: %v", name, item, err))
				}
				p.Enum = append(p.Enum, val)
			}
		}
		if minRaw := strings.TrimSpace(f.Tag.Get("min")); minRaw != "" {
			mv, err := strconv.ParseFloat(minRaw, 64)
			if err != nil {
				panic(fmt.Sprintf("pluginrt: setting %s min: %v", name, err))
			}
			p.Minimum = &mv
		}
		if maxRaw := strings.TrimSpace(f.Tag.Get("max")); maxRaw != "" {
			mv, err := strconv.ParseFloat(maxRaw, 64)
			if err != nil {
				panic(fmt.Sprintf("pluginrt: setting %s max: %v", name, err))
			}
			p.Maximum = &mv
		}
		if _, err := p.coerce(p.Default); err != nil {
			panic(fmt.Sprintf("pluginrt: setting %s default: %v", name, err))
		}
		s.Properties[name] = p
		s.Order = append(s.Order, name)
		defaults[name] = p.Default
	}
	return s, defaults
}

func (p *Property) parseString(raw string) (any, error) {
	switch p.Type {
	case "integer":
		return strconv.ParseInt(raw, 10, 64)
	case "number":
		return strconv.ParseFloat(raw, 64)
	case "boolean":
		return strconv.ParseBool(raw)
	default:
		return raw, nil
	}
}

func (p *Property) coerce(v any) (any, error) {
	var out any
	switch p.Type {
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%v is not a boolean", v)
		}
		out = b
	case "string":
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%v is not a string", v)
		}
		out = s
	case "integer", "number":
		var f float64
		switch n := v.(type) {
		case int:
			f = float64(n)
		case int32:
			f = float64(n)
		case int64:
			f = float64(n)
		case float64:
			f = n
		default:
			return nil, fmt.Errorf("%v is not a number", v)
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%v is not a finite number", v)
		}
		if p.Minimum != nil && f < *p.Minimum {
			return nil, fmt.Errorf("%v is below minimum %v", v, *p.Minimum)
		}
		if p.Maximum != nil && f > *p.Maximum {
			return nil, fmt.Errorf("%v exceeds maximum %v", v, *p.Maximum)
		}
		if p.Type == "integer" {
			if f != math.Trunc(f) {
				return nil, fmt.Errorf("%v is not an integer", v)
			}
			out = int64(f)
		} else {
			out = f
		}
	}
	if len(p.Enum) > 0 && !slices.Contains(p.Enum, out) {
		return nil, fmt.Errorf("%v is not in allowed values %v", v, p.Enum)
	}
	return out, nil
}

// Validate checks and normalizes user-supplied config keys against the Schema.
func (s *Schema) Validate(cfg map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		prop := s.Properties[k]
		if prop == nil {
			return nil, fmt.Errorf("unknown setting %q", k)
		}
		coerced, err := prop.coerce(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = coerced
	}
	return out, nil
}
