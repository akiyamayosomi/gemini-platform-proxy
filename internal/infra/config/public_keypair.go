package config

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
)

const (
	PublicServicePrivPrefix = "vpriv1."
	PublicServicePubPrefix  = "vpub1."
)

var (
	errInvalidPublicServicePrivKey = errors.New("invalid public service P-256 private key")
	errInvalidPublicServicePubKey  = errors.New("invalid public service P-256 public key")
)

var fallbackPublicKeyPair = sync.OnceValues(func() (string, string) {
	privStr, pubStr, err := GeneratePublicServiceKeyPair()
	if err != nil {
		panic("cannot generate fallback public service keypair: " + err.Error())
	}
	return privStr, pubStr
})

// GeneratePublicServiceKeyPair 生成一对新的 P-256 非对称密钥对（vpriv1.<base64url> / vpub1.<base64url>）。
func GeneratePublicServiceKeyPair() (privStr, pubStr string, err error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	privStr = PublicServicePrivPrefix + base64.RawURLEncoding.EncodeToString(priv.Bytes())
	pubStr = PublicServicePubPrefix + base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	return privStr, pubStr, nil
}

// ParsePublicServicePrivateKey 解析并严格校验 vpriv1.<base64url> 编码的 32 字节 P-256 私钥。
func ParsePublicServicePrivateKey(privStr string) (*ecdh.PrivateKey, error) {
	rawB64, ok := strings.CutPrefix(strings.TrimSpace(privStr), PublicServicePrivPrefix)
	if !ok || rawB64 == "" {
		return nil, errInvalidPublicServicePrivKey
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(rawB64)
	if err != nil || len(raw) != 32 {
		return nil, errInvalidPublicServicePrivKey
	}
	priv, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, errInvalidPublicServicePrivKey
	}
	return priv, nil
}

// ParsePublicServicePublicKey 解析并严格校验 vpub1.<base64url> 编码的 65 字节未压缩 P-256 公钥。
func ParsePublicServicePublicKey(pubStr string) (*ecdh.PublicKey, error) {
	rawB64, ok := strings.CutPrefix(strings.TrimSpace(pubStr), PublicServicePubPrefix)
	if !ok || rawB64 == "" {
		return nil, errInvalidPublicServicePubKey
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(rawB64)
	if err != nil || len(raw) != 65 || raw[0] != 0x04 {
		return nil, errInvalidPublicServicePubKey
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, errInvalidPublicServicePubKey
	}
	return pub, nil
}

// DerivePublicServicePublicKey 从 vpriv1. 私钥派生对应的 93 字符 vpub1. 公钥。
func DerivePublicServicePublicKey(privStr string) (pubStr string, err error) {
	priv, err := ParsePublicServicePrivateKey(privStr)
	if err != nil {
		return "", err
	}
	return PublicServicePubPrefix + base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), nil
}

// ValidPublicServicePrivateKey 判断字符串是否为合法的 vpriv1. P-256 私钥。
func ValidPublicServicePrivateKey(privStr string) bool {
	_, err := ParsePublicServicePrivateKey(privStr)
	return err == nil
}
