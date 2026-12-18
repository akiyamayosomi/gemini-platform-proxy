package transform

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const nativeToolIDPrefix = "vtx4."

type nativeToolID struct {
	ID        string `json:"id"`
	Signature string `json:"signature,omitempty"`
}

func encodeNativeToolID(id, signature string) string {
	b, _ := json.Marshal(nativeToolID{ID: id, Signature: signature})
	return nativeToolIDPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func decodeNativeToolID(id string) (nativeToolID, error) {
	if !strings.HasPrefix(id, nativeToolIDPrefix) {
		return nativeToolID{ID: id}, nil
	}
	b, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, nativeToolIDPrefix))
	if e != nil {
		return nativeToolID{}, fmt.Errorf("invalid native tool-call ID")
	}
	var v nativeToolID
	if json.Unmarshal(b, &v) != nil || v.ID == "" {
		return nativeToolID{}, fmt.Errorf("invalid native tool-call ID")
	}
	return v, nil
}
