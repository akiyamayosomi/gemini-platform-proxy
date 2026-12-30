package diagnostics

import (
	"fmt"
	"sync/atomic"
	"unicode/utf8"
)

// DefaultMaxEntryKB 是单条失败诊断记录的默认体积上限（KB）。
const DefaultMaxEntryKB = 64

// maxEntryKB 保存当前单条失败诊断体积上限（KB）：
// -1 表示未显式设置（回退默认 64）；0 表示不限制；>0 表示启用对应 KB 上限。
//
//nolint:gochecknoglobals // Runtime hot-reloadable size cap for failure diagnostics
var maxEntryKB atomic.Int64

func init() {
	maxEntryKB.Store(-1)
}

// SetMaxEntryKB 动态设置单条失败诊断体积上限（KB）；0 表示不限制，负数忽略。
func SetMaxEntryKB(kb int) {
	if kb < 0 {
		return
	}
	maxEntryKB.Store(int64(kb))
}

// MaxEntryKB 返回当前单条失败诊断体积上限（KB），默认 64；0 表示不限制。
func MaxEntryKB() int {
	v := maxEntryKB.Load()
	if v < 0 {
		return DefaultMaxEntryKB
	}
	return int(v)
}

func entryTotalBytes(e Entry) int {
	return len(e.Path) + len(e.Headers) + len(e.Body) + len(e.Details)
}

// foldLargeArrays 递归折叠长度 > 8 的数组：保留前 3 项 + "[已省略 N 项]" + 后 3 项。
func foldLargeArrays(v any) any {
	switch x := v.(type) {
	case []any:
		if len(x) > 8 {
			out := make([]any, 0, 7)
			for i := range 3 {
				out = append(out, foldLargeArrays(x[i]))
			}
			out = append(out, fmt.Sprintf("[已省略 %d 项]", len(x)-6))
			for i := len(x) - 3; i < len(x); i++ {
				out = append(out, foldLargeArrays(x[i]))
			}
			return out
		}
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = foldLargeArrays(elem)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = foldLargeArrays(val)
		}
		return out
	case map[int]any:
		out := make(map[int]any, len(x))
		for k, val := range x {
			out[k] = foldLargeArrays(val)
		}
		return out
	default:
		return v
	}
}

// truncateUTF8 在不超过 maxBytes 字节的前提下按 UTF-8 字符边界安全截断字符串。
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// buildTruncatedObject 构造合法 JSON 截断对象 {"truncated":true,"original_bytes":N,"preview":"..."}，
// 通过二分搜索精确控制序列化后的 JSON 字节数不超过 maxJSONBytes（至少保留 preview="" 的合法结构）。
func buildTruncatedObject(origJSON string, maxJSONBytes int, encode func(any) string) map[string]any {
	makeObj := func(preview string) map[string]any {
		return map[string]any{
			"truncated":      true,
			"original_bytes": len(origJSON),
			"preview":        preview,
		}
	}
	emptyObj := makeObj("")
	if maxJSONBytes <= 0 || len(encode(emptyObj)) >= maxJSONBytes {
		return emptyObj
	}
	lo, hi := 0, min(len(origJSON), maxJSONBytes)
	best := ""
	for lo <= hi {
		mid := lo + (hi-lo)/2
		cand := truncateUTF8(origJSON, mid)
		if len(encode(makeObj(cand))) <= maxJSONBytes {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return makeObj(best)
}

// applyDiagnosticSizeLimit 按 MaxEntryKB 对诊断条目执行分级智能瘦身：
// 1. 先折叠入站 body、details["outbound_body_shapes"] 与 attempts[i].response_body 中的超长数组（>8 项），
//    完整保住 outcome/wire_status/attempt_count 及 attempts 的状态码/网络错误/全部耗时字段；
// 2. 若仍超出上限，先将 details["outbound_body_shapes"] 收缩为合法 JSON 截断对象；
// 3. 若仍超出上限，再将入站 Body 收缩为合法 JSON 截断对象；
// 4. 若仍超出上限（如上游返回 20KB–64KB 大错误 JSON），再将 attempts[i].response_body 收缩为合法 JSON 截断对象，
//    确保最终始终为合法 JSON 且总大小在基础元信息允许范围内 <= maxBytes。
func applyDiagnosticSizeLimit(
	inboundPath string,
	headersJSON string,
	bodyVal any,
	shapesVal map[int]any,
	attempts []attemptData,
	details map[string]any,
	status int,
	encode func(any) string,
) Entry {
	origBodyJSON := encode(bodyVal)
	origShapesJSON := encode(shapesVal)
	details["attempts"] = attempts
	details["outbound_body_shapes"] = shapesVal
	entry := Entry{
		Path:    inboundPath,
		Headers: headersJSON,
		Body:    origBodyJSON,
		Details: encode(details),
		Status:  status,
	}

	maxBytes := MaxEntryKB() * 1024
	if maxBytes <= 0 || entryTotalBytes(entry) <= maxBytes {
		return entry
	}

	// 预先快照每个 attempt 的原始 response_body JSON，确保后续截断时 original_bytes 准确。
	origAttemptRespJSON := make([]string, len(attempts))
	for i := range attempts {
		if attempts[i].ResponseBody != nil {
			origAttemptRespJSON[i] = encode(attempts[i].ResponseBody)
		}
	}

	// 第 1 步：结构折叠（入站 body、outbound_body_shapes 与 attempts[i].response_body），不触碰元信息与耗时字段。
	foldedBody := foldLargeArrays(bodyVal)
	foldedShapes := foldLargeArrays(shapesVal)
	for i := range attempts {
		if attempts[i].ResponseBody != nil {
			attempts[i].ResponseBody = foldLargeArrays(attempts[i].ResponseBody)
		}
	}
	details["attempts"] = attempts
	details["outbound_body_shapes"] = foldedShapes
	entry.Body = encode(foldedBody)
	entry.Details = encode(details)
	if entryTotalBytes(entry) <= maxBytes {
		return entry
	}

	// 第 2 步：优先收缩 details["outbound_body_shapes"]。
	minShapesObj := buildTruncatedObject(origShapesJSON, 0, encode)
	minShapesJSON := encode(minShapesObj)
	details["outbound_body_shapes"] = minShapesObj
	minDetailsJSON := encode(details)
	detailsOverhead := len(minDetailsJSON) - len(minShapesJSON)
	baseFixed := len(entry.Path) + len(entry.Headers)

	if baseFixed+len(entry.Body)+len(minDetailsJSON) <= maxBytes {
		shapesBudget := maxBytes - baseFixed - len(entry.Body) - detailsOverhead
		details["outbound_body_shapes"] = buildTruncatedObject(origShapesJSON, shapesBudget, encode)
		entry.Details = encode(details)
		return entry
	}

	// 第 3 步：outbound_body_shapes 已缩至最小但仍超限，继续收缩入站 Body。
	entry.Details = minDetailsJSON
	minBodyObj := buildTruncatedObject(origBodyJSON, 0, encode)
	minBodyJSON := encode(minBodyObj)
	if baseFixed+len(minBodyJSON)+len(entry.Details) <= maxBytes {
		bodyBudget := maxBytes - baseFixed - len(entry.Details)
		entry.Body = encode(buildTruncatedObject(origBodyJSON, bodyBudget, encode))
		return entry
	}

	// 第 4 步：outbound_body_shapes 与 Body 均缩至最小仍超限，进一步收缩 attempts[i].response_body。
	entry.Body = minBodyJSON
	var nonNilRespIdx []int
	minRespLen := make(map[int]int, len(attempts))
	for i := range attempts {
		if attempts[i].ResponseBody == nil {
			continue
		}
		nonNilRespIdx = append(nonNilRespIdx, i)
		minRespObj := buildTruncatedObject(origAttemptRespJSON[i], 0, encode)
		minRespLen[i] = len(encode(minRespObj))
		attempts[i].ResponseBody = minRespObj
	}
	if len(nonNilRespIdx) == 0 {
		return entry
	}
	details["attempts"] = attempts
	minAllDetailsJSON := encode(details)
	spare := maxBytes - baseFixed - len(entry.Body) - len(minAllDetailsJSON)
	if spare > 0 {
		perRespExtra := spare / len(nonNilRespIdx)
		for _, idx := range nonNilRespIdx {
			respBudget := minRespLen[idx] + perRespExtra
			attempts[idx].ResponseBody = buildTruncatedObject(origAttemptRespJSON[idx], respBudget, encode)
		}
		details["attempts"] = attempts
	}
	entry.Details = encode(details)
	return entry
}
