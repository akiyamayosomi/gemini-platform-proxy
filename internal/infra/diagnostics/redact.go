package diagnostics

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const (
	hidden      = "[已脱敏]"
	chatHidden  = "[聊天内容已脱敏]"
	mediaHidden = "[媒体数据已省略]"
)

var (
	secretTextPattern   = regexp.MustCompile(`(?:(?:vxe1|vx1|vpriv1)\.[A-Za-z0-9_.-]+|AQ\.[A-Za-z0-9_.-]{6,}|AIza[A-Za-z0-9_-]{8,}|sk-[A-Za-z0-9_-]{6,})`)
	bearerTextPattern   = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9_.:~+/-]+=*)`)
	jsonSecretKVPattern = regexp.MustCompile(`(?i)("(?:client[_-]?secret|access[_-]?token|refresh[_-]?token|id[_-]?token|api[_-]?key|apikey|access[_-]?key|auth[_-]?token|private[_-]?key|password|secret|authorization|proxy[_-]?authorization|cookie|set[_-]?cookie)"\s*:\s*)"(?:\\.|[^"\\])*"`)
	kvSecretPattern     = regexp.MustCompile(`(?i)(^|[&?;\s])((?:client[_-]?secret|access[_-]?token|refresh[_-]?token|id[_-]?token|api[_-]?key|apikey|access[_-]?key|auth[_-]?token|token|key|secret|password|bundle)=)([^&\s"';,}]+)`)
	fieldNormalizer     = strings.NewReplacer("_", "", "-", "")
)

var sensitiveQueryKeys = map[string]bool{
	"key":          true,
	"apikey":       true,
	"accesskey":    true,
	"accesstoken":  true,
	"refreshtoken": true,
	"idtoken":      true,
	"token":        true,
	"authtoken":    true,
	"bundle":       true,
	"secret":       true,
	"clientsecret": true,
	"password":     true,
}

var sensitiveHeaderKeys = map[string]bool{
	"authorization":       true,
	"x-goog-api-key":      true,
	"x-api-key":           true,
	"api-key":             true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
}

var sensitiveBodyKeys = map[string]bool{
	"key":                true,
	"apikey":             true,
	"accesskey":          true,
	"accesstoken":        true,
	"refreshtoken":       true,
	"idtoken":            true,
	"token":              true,
	"authtoken":          true,
	"authorization":      true,
	"proxyauthorization": true,
	"cookie":             true,
	"setcookie":          true,
	"password":           true,
	"secret":             true,
	"clientsecret":       true,
	"privatekey":         true,
	"bundle":             true,
	"continuationtoken":  true,
	"thoughtsignature":   true,
	"thought_signature":  true,
}

func normalizeFieldKey(name string) string {
	return strings.ToLower(fieldNormalizer.Replace(strings.TrimSpace(name)))
}

func looksSecret(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "sk-") ||
		strings.HasPrefix(lower, "aiza") ||
		strings.HasPrefix(lower, "aq.") ||
		strings.HasPrefix(lower, "vxe1.") ||
		strings.HasPrefix(lower, "vx1.") ||
		strings.HasPrefix(lower, "vpriv1.") {
		return true
	}
	return secretTextPattern.MatchString(trimmed)
}

// RedactText 对任意自由文本中的凭据片段（含 vxe1./vx1. 凭据包、vpriv1. 私钥、AQ.、AIza、sk-）进行脱敏替换。
func RedactText(s string) string {
	return redactTextWithSecrets(s, nil)
}

// RedactTextWithSecrets 对自由文本中的内置凭据模式及额外指定的密钥值进行脱敏替换，不改动普通对话正文。
func RedactTextWithSecrets(s string, extraSecrets []string) string {
	return redactTextWithSecrets(s, extraSecrets)
}

// RedactURL 仅脱敏 URL 中的账密、路径敏感片段与敏感 query 参数值（如 key/token/api_key/bundle 等），
// 完整保留非敏感路径与查询参数（如 alt=sse）。
func RedactURL(rawURL string, extraSecrets []string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u == nil {
		return redactTextWithSecrets(rawURL, extraSecrets)
	}
	cp := *u
	if cp.User != nil {
		_, hasPass := cp.User.Password()
		user := cp.User.Username()
		if hasPass || looksSecret(user) || containsExtraSecret(user, extraSecrets) {
			cp.User = url.User(hidden)
		}
	}
	if cp.Path != "" {
		cp.Path = safePath(cp.Path, extraSecrets)
		cp.RawPath = ""
	}
	if cp.RawQuery != "" {
		parts := strings.Split(cp.RawQuery, "&")
		for i, part := range parts {
			if part == "" {
				continue
			}
			rawKey, rawVal, hasEq := strings.Cut(part, "=")
			keyUnesc, kErr := url.QueryUnescape(rawKey)
			if kErr != nil {
				keyUnesc = rawKey
			}
			redactedKey := safeField(keyUnesc, extraSecrets)
			if !hasEq {
				if redactedKey == hidden || sensitiveQueryKeys[normalizeFieldKey(keyUnesc)] {
					parts[i] = hidden
				} else {
					parts[i] = redactTextWithSecrets(part, extraSecrets)
				}
				continue
			}
			valUnesc, vErr := url.QueryUnescape(rawVal)
			if vErr != nil {
				valUnesc = rawVal
			}
			if redactedKey == hidden {
				parts[i] = hidden + "=" + hidden
				continue
			}
			if sensitiveQueryKeys[normalizeFieldKey(keyUnesc)] ||
				looksSecret(valUnesc) || looksSecret(rawVal) ||
				containsExtraSecret(valUnesc, extraSecrets) || containsExtraSecret(rawVal, extraSecrets) {
				parts[i] = rawKey + "=" + hidden
				continue
			}
			if cleaned := redactTextWithSecrets(valUnesc, extraSecrets); cleaned != valUnesc {
				parts[i] = rawKey + "=" + cleaned
			}
		}
		cp.RawQuery = strings.Join(parts, "&")
	}
	if cp.Fragment != "" {
		cp.Fragment = redactTextWithSecrets(cp.Fragment, extraSecrets)
	}
	return cp.String()
}

// RedactHeaderMap 返回脱敏后的 HTTP 头副本（不修改入参）：
// 对敏感头（Authorization、X-Goog-Api-Key、Cookie、Set-Cookie、Proxy-Authorization）及包含凭据的值替换为 [已脱敏]。
func RedactHeaderMap(h http.Header, extraSecrets []string) http.Header {
	if h == nil {
		return nil
	}
	out := make(http.Header, len(h))
	for name, values := range h {
		safeKey := safeField(name, extraSecrets)
		lowerName := strings.ToLower(strings.TrimSpace(name))
		if safeKey == hidden || sensitiveHeaderKeys[lowerName] {
			out[safeKey] = []string{hidden}
			continue
		}
		cleaned := make([]string, len(values))
		for i, val := range values {
			if looksSecret(val) || containsExtraSecret(val, extraSecrets) {
				cleaned[i] = hidden
			} else {
				cleaned[i] = redactTextWithSecrets(val, extraSecrets)
			}
		}
		out[safeKey] = cleaned
	}
	return out
}

// RedactHeaderJSON 对序列化为 JSON 的 HTTP 头文本执行脱敏（支持 map[string][]string 与单值 map[string]string）。
func RedactHeaderJSON(raw string, extraSecrets []string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	var hdr http.Header
	if err := json.Unmarshal([]byte(trimmed), &hdr); err == nil && hdr != nil {
		redacted := RedactHeaderMap(hdr, extraSecrets)
		if b, mErr := json.Marshal(redacted); mErr == nil {
			return string(b)
		}
	}
	var flat map[string]string
	if err := json.Unmarshal([]byte(trimmed), &flat); err == nil && flat != nil {
		h := make(http.Header, len(flat))
		for k, v := range flat {
			h.Set(k, v)
		}
		redacted := RedactHeaderMap(h, extraSecrets)
		out := make(map[string]string, len(redacted))
		for k, vals := range redacted {
			if len(vals) > 0 {
				out[k] = vals[0]
			}
		}
		if b, mErr := json.Marshal(out); mErr == nil {
			return string(b)
		}
	}
	return RedactHTTPLogBody(raw, extraSecrets)
}

// RedactHTTPLogBody 对完整 HTTP 日志（含非 Express 的 OAuth2/订阅/探活请求体、响应体与错误文本）
// 执行敏感凭据脱敏：覆盖内置密钥模式、Bearer 令牌、JSON 及 form/query 敏感键值（如 client_secret/access_token/refresh_token），
// 同时完整保留普通业务正文。
func RedactHTTPLogBody(s string, extraSecrets []string) string {
	if s == "" {
		return s
	}
	out := redactTextWithSecrets(s, extraSecrets)
	out = bearerTextPattern.ReplaceAllStringFunc(out, func(m string) string {
		parts := strings.Fields(m)
		if len(parts) == 2 && parts[1] != hidden {
			return parts[0] + " " + hidden
		}
		return m
	})
	out = jsonSecretKVPattern.ReplaceAllString(out, `${1}"`+hidden+`"`)
	out = kvSecretPattern.ReplaceAllString(out, `${1}${2}`+hidden)
	return out
}

func isStandaloneSecretToken(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n{}[]\"',;") {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "sk-") ||
		strings.HasPrefix(lower, "aiza") ||
		strings.HasPrefix(lower, "aq.") ||
		strings.HasPrefix(lower, "vxe1.") ||
		strings.HasPrefix(lower, "vx1.") ||
		strings.HasPrefix(lower, "vpriv1.")
}

func redactTextWithSecrets(s string, extraSecrets []string) string {
	if s == "" {
		return s
	}
	trimmed := strings.TrimSpace(s)
	for _, sec := range extraSecrets {
		sec = strings.TrimSpace(sec)
		if sec != "" && trimmed == sec {
			return hidden
		}
	}
	if isStandaloneSecretToken(trimmed) {
		return hidden
	}
	out := secretTextPattern.ReplaceAllString(s, hidden)
	out = bearerTextPattern.ReplaceAllStringFunc(out, func(m string) string {
		parts := strings.Fields(m)
		if len(parts) == 2 && looksSecret(parts[1]) {
			return parts[0] + " " + hidden
		}
		return m
	})
	for _, sec := range extraSecrets {
		sec = strings.TrimSpace(sec)
		if sec != "" {
			out = strings.ReplaceAll(out, sec, hidden)
		}
	}
	return out
}

func safeField(name string, extraSecrets []string) string {
	if name == "" {
		return ""
	}
	for _, sec := range extraSecrets {
		if sec != "" && strings.Contains(name, sec) {
			return hidden
		}
	}
	if looksSecret(name) {
		return hidden
	}
	return redactTextWithSecrets(name, extraSecrets)
}

func safePath(path string, extraSecrets []string) string {
	if path == "" {
		return ""
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = redactTextWithSecrets(part, extraSecrets)
	}
	return strings.Join(parts, "/")
}

func queryShape(rawQuery string, extraSecrets []string) map[string]any {
	out := map[string]any{}
	if rawQuery == "" {
		return out
	}
	parsed, _ := url.ParseQuery(rawQuery)
	for name, values := range parsed {
		if len(out) >= 64 {
			out["[还有查询字段]"] = true
			break
		}
		key := safeField(name, extraSecrets)
		if key == hidden || sensitiveQueryKeys[normalizeFieldKey(name)] {
			out[key] = hidden
			continue
		}
		cleaned := make([]string, len(values))
		anySecret := false
		for i, val := range values {
			if looksSecret(val) || containsExtraSecret(val, extraSecrets) {
				anySecret = true
				break
			}
			cleaned[i] = redactTextWithSecrets(val, extraSecrets)
		}
		if anySecret {
			out[key] = hidden
		} else if len(cleaned) == 1 {
			out[key] = cleaned[0]
		} else {
			out[key] = cleaned
		}
	}
	return out
}

func headersShape(h http.Header, extraSecrets []string) map[string]any {
	out := map[string]any{}
	for name, values := range h {
		if len(out) >= 64 {
			out["[还有请求头]"] = true
			break
		}
		key := safeField(name, extraSecrets)
		lowerName := strings.ToLower(strings.TrimSpace(name))
		if key == hidden || sensitiveHeaderKeys[lowerName] {
			out[key] = hidden
			continue
		}
		cleaned := make([]string, len(values))
		anySecret := false
		for i, val := range values {
			if looksSecret(val) || containsExtraSecret(val, extraSecrets) {
				anySecret = true
				break
			}
			cleaned[i] = redactTextWithSecrets(val, extraSecrets)
		}
		if anySecret {
			out[key] = hidden
		} else if len(cleaned) == 1 {
			out[key] = cleaned[0]
		} else {
			out[key] = cleaned
		}
	}
	return out
}

func containsExtraSecret(s string, extraSecrets []string) bool {
	for _, sec := range extraSecrets {
		sec = strings.TrimSpace(sec)
		if sec != "" && strings.Contains(s, sec) {
			return true
		}
	}
	return false
}

func bodyShape(r io.Reader) any {
	return bodyShapeWithSecrets(r, nil)
}

func bodyShapeWithSecrets(r io.Reader, extraSecrets []string) any {
	dec := json.NewDecoder(io.LimitReader(r, 4<<20))
	dec.UseNumber()
	budget := 4000
	tree, err := shapeValue(dec, "", "", false, 0, &budget, extraSecrets)
	if err != nil {
		return map[string]any{"shape": tree, "incomplete": true}
	}
	return tree
}

func responseBodyShape(raw []byte, extraSecrets []string) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		var probe any
		if json.Unmarshal(trimmed, &probe) == nil {
			return bodyShapeWithSecrets(bytes.NewReader(trimmed), extraSecrets)
		}
	}
	// 尝试从 SSE 错误流中提取最后一个 JSON data 帧
	if strings.Contains(string(trimmed), "data:") {
		var frames []any
		for line := range strings.SplitSeq(string(trimmed), "\n") {
			line = strings.TrimSpace(line)
			if rest, ok := strings.CutPrefix(line, "data:"); ok {
				rest = strings.TrimSpace(rest)
				if rest == "" || rest == "[DONE]" {
					continue
				}
				if len(rest) > 0 && (rest[0] == '{' || rest[0] == '[') {
					frames = append(frames, bodyShapeWithSecrets(strings.NewReader(rest), extraSecrets))
				}
			}
		}
		if len(frames) == 1 {
			return frames[0]
		}
		if len(frames) > 1 {
			return frames
		}
	}
	text := string(trimmed)
	if len(text) > 4096 {
		text = text[:4096] + "...[truncated]"
	}
	return redactTextWithSecrets(text, extraSecrets)
}

func isChatSubtreeRoot(normField string) bool {
	switch normField {
	case "contents", "messages", "systeminstruction", "candidates", "choices", "toolcalls":
		return true
	}
	return false
}

func isWholeChatValueRedacted(normField, normParent string, inChat bool) bool {
	switch normField {
	case "args", "arguments":
		return inChat || normParent == "functioncall" || normParent == "function"
	case "response":
		return normParent == "functionresponse"
	case "code":
		return normParent == "executablecode"
	case "output":
		return normParent == "codeexecutionresult"
	}
	return false
}

func isMediaPayloadField(normField, normParent string) bool {
	if normField == "b64json" {
		return true
	}
	if normField == "data" && (normParent == "inlinedata" || normParent == "inputaudio" || normParent == "filedata") {
		return true
	}
	return false
}

func skipCurrentTokenValue(dec *json.Decoder, firstToken json.Token, depth int) error {
	if depth >= 64 {
		return io.ErrShortBuffer
	}
	switch firstToken {
	case json.Delim('{'):
		for dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			valTok, err := dec.Token()
			if err != nil {
				return err
			}
			if err := skipCurrentTokenValue(dec, valTok, depth+1); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case json.Delim('['):
		for dec.More() {
			elemTok, err := dec.Token()
			if err != nil {
				return err
			}
			if err := skipCurrentTokenValue(dec, elemTok, depth+1); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	default:
		return nil
	}
}

func shapeValue(dec *json.Decoder, name, parent string, inChat bool, depth int, budget *int, extraSecrets []string) (any, error) {
	if depth >= 32 || *budget <= 0 {
		return "[结构超出诊断记录上限]", io.ErrShortBuffer
	}
	*budget = *budget - 1
	token, err := dec.Token()
	if err != nil {
		return "[请求体不可解析或超出记录上限]", err
	}

	normField := normalizeFieldKey(name)
	normParent := normalizeFieldKey(parent)

	if sensitiveBodyKeys[normField] {
		if err := skipCurrentTokenValue(dec, token, depth+1); err != nil {
			return hidden, err
		}
		return hidden, nil
	}
	if isMediaPayloadField(normField, normParent) {
		if err := skipCurrentTokenValue(dec, token, depth+1); err != nil {
			return mediaHidden, err
		}
		return mediaHidden, nil
	}
	if isWholeChatValueRedacted(normField, normParent, inChat) {
		if err := skipCurrentTokenValue(dec, token, depth+1); err != nil {
			return chatHidden, err
		}
		return chatHidden, nil
	}

	nextInChat := inChat || isChatSubtreeRoot(normField)

	switch token {
	case json.Delim('{'):
		obj := map[string]any{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return obj, err
			}
			field := keyTok.(string)
			child, err := shapeValue(dec, field, name, nextInChat, depth+1, budget, extraSecrets)
			obj[safeField(field, extraSecrets)] = child
			if err != nil {
				return obj, err
			}
		}
		_, err := dec.Token()
		return obj, err
	case json.Delim('['):
		items := []any{}
		for dec.More() {
			item, err := shapeValue(dec, name, parent, nextInChat, depth+1, budget, extraSecrets)
			items = append(items, item)
			if err != nil {
				return items, err
			}
		}
		_, err := dec.Token()
		return items, err
	}

	if token == nil {
		return nil, nil
	}
	switch v := token.(type) {
	case bool, json.Number:
		return v, nil
	case string:
		if strings.HasPrefix(v, "data:") && strings.Contains(v, ";base64,") {
			return mediaHidden, nil
		}
		if normField == "data" && len(v) > 256 && !strings.ContainsAny(v, " \t\r\n") {
			return mediaHidden, nil
		}
		if (normField == "id" || normField == "toolcallid") && strings.HasPrefix(v, "vtx4.") {
			return idShape(v), nil
		}
		if normField == "prompt" {
			return chatHidden, nil
		}
		if inChat {
			switch normField {
			case "text", "content", "reasoningcontent", "reasoning":
				return chatHidden, nil
			}
		}
		return redactTextWithSecrets(v, extraSecrets), nil
	default:
		return token, nil
	}
}

func idShape(v string) any {
	opaque, encoded := strings.CutPrefix(v, "vtx4.")
	result := map[string]any{"value": hidden, "arena_encoded_id": encoded}
	if encoded && len(opaque) <= 32<<10 {
		raw, err := base64.RawURLEncoding.DecodeString(opaque)
		var fields struct {
			Signature string `json:"signature"`
		}
		if err == nil && json.Unmarshal(raw, &fields) == nil {
			result["has_embedded_signature"] = fields.Signature != ""
		}
	}
	return result
}
