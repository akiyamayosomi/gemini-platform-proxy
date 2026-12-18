package transform

import (
	"strconv"
	"strings"
)

// geminiAllowedSchemaFields 是 functionDeclarations.parameters 的 JSON Schema 字段白名单。
var geminiAllowedSchemaFields = map[string]bool{ //nolint:gochecknoglobals
	"anyOf": true, "default": true, "description": true, "enum": true,
	"example": true, "format": true, "items": true,
	"maxItems": true, "maxLength": true, "maxProperties": true, "maximum": true,
	"minItems": true, "minLength": true, "minProperties": true, "minimum": true,
	"nullable": true, "pattern": true, "properties": true, "propertyOrdering": true,
	"required": true, "title": true, "type": true,
}

// schemaUnsupportedKeys 是 Vertex AI 原生 Schema 不支持、需剥离的 JSON-Schema 关键字。
var schemaUnsupportedKeys = map[string]bool{ //nolint:gochecknoglobals
	"$schema": true, "$id": true, "$defs": true, "$ref": true, "definitions": true,
	"additionalProperties": true, "patternProperties": true, "unevaluatedProperties": true,
	"dependentSchemas": true, "if": true, "then": true, "else": true,
	"allOf": true, "oneOf": true, "not": true,
}

var schemaValidTypes = map[string]bool{ //nolint:gochecknoglobals
	"STRING": true, "INTEGER": true, "NUMBER": true,
	"BOOLEAN": true, "ARRAY": true, "OBJECT": true,
}

var schemaNumericConstraints = [...]string{"minItems", "maxItems", "minProperties", "maxProperties", "minLength", "maxLength"} //nolint:gochecknoglobals

// cleanFunctionParameters 递归用 Gemini 白名单清洗 JSON Schema，剔除上游不支持的字段。
func cleanFunctionParameters(schema any) any {
	switch s := schema.(type) {
	case []any:
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = cleanFunctionParameters(item)
		}
		return out
	case map[string]any:
		cleaned := map[string]any{}
		for key, value := range s {
			if !geminiAllowedSchemaFields[key] {
				continue
			}
			switch key {
			case "properties":
				if vm, ok := value.(map[string]any); ok {
					props := map[string]any{}
					for k, v := range vm {
						props[k] = cleanFunctionParameters(v)
					}
					cleaned[key] = props
					continue
				}
				cleaned[key] = value
			case "items":
				if _, ok := value.(map[string]any); ok {
					cleaned[key] = cleanFunctionParameters(value)
					continue
				}
				cleaned[key] = value
			case "anyOf":
				if vl, ok := value.([]any); ok {
					out := make([]any, len(vl))
					for i, item := range vl {
						out[i] = cleanFunctionParameters(item)
					}
					cleaned[key] = out
					continue
				}
				cleaned[key] = value
			default:
				cleaned[key] = value
			}
		}
		return cleaned
	default:
		return schema
	}
}

// toTransportSchema 将清洗后的 JSON Schema 归一为 Vertex REST Protobuf JSON Schema 形态：
//   - type 规范为全大写枚举（STRING/INTEGER/NUMBER/BOOLEAN/ARRAY/OBJECT），无 type 时不强加 OBJECT；
//   - properties 保持 JSON 对象形态（递归规范各属性）；
//   - 保留 anyOf / title 并递归规范 items / anyOf；
//   - 数值约束字段转为字符串以对齐 Protobuf int64 JSON 编码。
func toTransportSchema(schema any) any {
	m, ok := schema.(map[string]any)
	if !ok {
		return schema
	}
	out := map[string]any{}
	for k, v := range m {
		if schemaUnsupportedKeys[k] {
			continue
		}
		out[k] = v
	}

	if rawType, exists := out["type"]; exists && rawType != nil {
		switch t := rawType.(type) {
		case []any:
			picked := "string"
			for _, item := range t {
				if s, ok := item.(string); ok && s != "null" {
					picked = s
					break
				}
			}
			out["type"] = strings.ToUpper(picked)
		case string:
			out["type"] = strings.ToUpper(t)
		default:
			out["type"] = "OBJECT"
		}
		if !schemaValidTypes[out["type"].(string)] {
			out["type"] = "STRING"
		}
	} else {
		// An anyOf-only schema must not acquire an incompatible OBJECT type.
		delete(out, "type")
	}

	if props, ok := out["properties"].(map[string]any); ok {
		restProps := make(map[string]any, len(props))
		for key, value := range props {
			restProps[key] = toTransportSchema(value)
		}
		out["properties"] = restProps
	}

	if items, ok := out["items"].(map[string]any); ok {
		out["items"] = toTransportSchema(items)
	}
	if variants, ok := out["anyOf"].([]any); ok {
		converted := make([]any, len(variants))
		for i, variant := range variants {
			converted[i] = toTransportSchema(variant)
		}
		out["anyOf"] = converted
	}

	for _, field := range schemaNumericConstraints {
		if v, ok := out[field]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				out[field] = strconv.FormatFloat(n, 'f', 0, 64)
			case int:
				out[field] = strconv.Itoa(n)
			case int64:
				out[field] = strconv.FormatInt(n, 10)
			case string:
			}
		}
	}

	return out
}
