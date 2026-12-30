package api

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

const MaxCredentialBundleBytes = 64*1024 - 64
const credentialBundlePrefix = "vxe1."
const legacyCredentialBundlePrefix = "vx1."
const maxCredentialBundleAccounts = 64

const (
	vxe1KDFInfo          = "gemini-platform-proxy-vxe1"
	vxe1AAD              = "vxe1"
	vxe1PubKeyBytes      = 65
	vxe1NonceBytes       = 12
	vxe1GCMTagBytes      = 16
	vxe1MinPlaintextSize = 2
	vxe1MinPacketBytes   = vxe1PubKeyBytes + vxe1NonceBytes + vxe1GCMTagBytes + vxe1MinPlaintextSize
	credentialCacheCap   = 2048
)

const credentialDecryptFailMsg = "凭据包解密失败（可能填错了服务端公钥或服务端已更换密钥），请前往 /credentials 重新生成"

var errCredentialBundleAuth = errors.New(credentialDecryptFailMsg)

type credentialAccount struct {
	ProjectID string `json:"project_id"`
	Key       string `json:"key"`
}

type credentialBundle struct {
	Version     int                 `json:"v"`
	Accounts    []credentialAccount `json:"accounts"`
	DiscordPass string              `json:"dp,omitempty"`
}

type cachedCredentialBundle struct {
	accounts    []credentialAccount
	discordPass string
}

type cachedServerKey struct {
	privStr  string
	pubStr   string
	pubBytes []byte
	priv     *ecdh.PrivateKey
}

type credentialBundleDecryptor struct {
	serverKey atomic.Pointer[cachedServerKey]
	mu        sync.RWMutex
	entries   map[[32]byte]cachedCredentialBundle
}

var defaultBundleDecryptor = &credentialBundleDecryptor{
	entries: make(map[[32]byte]cachedCredentialBundle, 64),
}

func (d *credentialBundleDecryptor) resolveServerKey(privStr string) (*cachedServerKey, error) {
	trimmed := strings.TrimSpace(privStr)
	if cur := d.serverKey.Load(); cur != nil && cur.privStr == trimmed {
		return cur, nil
	}
	priv, err := config.ParsePublicServicePrivateKey(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	pubBytes := priv.PublicKey().Bytes()
	pubStr := config.PublicServicePubPrefix + base64.RawURLEncoding.EncodeToString(pubBytes)
	next := &cachedServerKey{
		privStr:  trimmed,
		pubStr:   pubStr,
		pubBytes: pubBytes,
		priv:     priv,
	}
	d.serverKey.Store(next)
	return next, nil
}

func credentialCacheKey(serverPub, token string) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(serverPub))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(token))
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func (d *credentialBundleDecryptor) open(serverPrivStr, token string) (credentialBundle, error) {
	if len(token) > MaxCredentialBundleBytes {
		return credentialBundle{}, errors.New("凭据包超过 64KB 请求头限制，请减少项目组")
	}
	if !strings.HasPrefix(token, credentialBundlePrefix) {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	sk, err := d.resolveServerKey(serverPrivStr)
	if err != nil {
		return credentialBundle{}, err
	}

	cacheKey := credentialCacheKey(sk.pubStr, token)
	d.mu.RLock()
	if cached, ok := d.entries[cacheKey]; ok {
		cp := slices.Clone(cached.accounts)
		dp := cached.discordPass
		d.mu.RUnlock()
		return credentialBundle{Version: 1, Accounts: cp, DiscordPass: dp}, nil
	}
	d.mu.RUnlock()

	packet, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(token, credentialBundlePrefix))
	if err != nil || len(packet) < vxe1MinPacketBytes {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	ephPubBytes := packet[0:vxe1PubKeyBytes]
	if ephPubBytes[0] != 0x04 {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	ephPub, err := ecdh.P256().NewPublicKey(ephPubBytes)
	if err != nil {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	iv := packet[vxe1PubKeyBytes : vxe1PubKeyBytes+vxe1NonceBytes]
	ciphertextWithTag := packet[vxe1PubKeyBytes+vxe1NonceBytes:]

	sharedSecret, err := sk.priv.ECDH(ephPub)
	if err != nil {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	salt := make([]byte, 130)
	copy(salt[0:65], ephPubBytes)
	copy(salt[65:130], sk.pubBytes)
	aesKey, err := hkdf.Key(sha256.New, sharedSecret, salt, vxe1KDFInfo, 32)
	if err != nil {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}
	plaintext, err := gcm.Open(nil, iv, ciphertextWithTag, []byte(vxe1AAD))
	if err != nil {
		return credentialBundle{}, fmt.Errorf("%w", errCredentialBundleAuth)
	}

	bundle, err := parseCredentialBundlePlaintext(plaintext)
	if err != nil {
		return credentialBundle{}, err
	}

	d.mu.Lock()
	if d.entries == nil || len(d.entries) >= credentialCacheCap {
		d.entries = make(map[[32]byte]cachedCredentialBundle, 256)
	}
	d.entries[cacheKey] = cachedCredentialBundle{
		accounts:    slices.Clone(bundle.Accounts),
		discordPass: bundle.DiscordPass,
	}
	d.mu.Unlock()

	return bundle, nil
}

func openCredentialBundle(serverPrivStr, token string) (credentialBundle, error) {
	return defaultBundleDecryptor.open(serverPrivStr, token)
}

func parseCredentialBundlePlaintext(raw []byte) (credentialBundle, error) {
	if !utf8.Valid(raw) {
		return credentialBundle{}, errors.New("凭据包格式无效")
	}
	var bundle credentialBundle
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&bundle) != nil {
		return credentialBundle{}, errors.New("凭据包格式无效")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return credentialBundle{}, errors.New("凭据包包含多余数据")
	}
	if bundle.Version != 1 || len(bundle.Accounts) == 0 {
		return credentialBundle{}, errors.New("凭据包缺少有效项目组")
	}
	if len(bundle.Accounts) > maxCredentialBundleAccounts {
		return credentialBundle{}, errors.New("凭据包最多包含 64 个项目组")
	}
	seen := map[credentialAccount]bool{}
	accounts := make([]credentialAccount, 0, len(bundle.Accounts))
	for _, a := range bundle.Accounts {
		if !express.ValidProjectID(a.ProjectID) || a.Key == "" || strings.IndexFunc(a.Key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return credentialBundle{}, errors.New("项目 ID 或 Google Key 格式无效")
		}
		if !seen[a] {
			seen[a] = true
			accounts = append(accounts, a)
		}
	}
	bundle.Accounts = accounts
	bundle.DiscordPass = strings.TrimSpace(bundle.DiscordPass)
	if len(bundle.DiscordPass) > 2048 || containsControlChars(bundle.DiscordPass) {
		return credentialBundle{}, errors.New("凭据包中的社区通行证格式无效")
	}
	return bundle, nil
}

// sealCredentialBundle 使用服务端公钥（vpub1.）将项目组明文加密为标准 vxe1. 凭据包。
func sealCredentialBundle(serverPub string, accounts []credentialAccount) (string, error) {
	return sealCredentialBundleWithDiscordPass(serverPub, accounts, "")
}

// sealCredentialBundleWithDiscordPass 使用服务端公钥将项目组与可选 Discord 通行证加密为 vxe1. 凭据包。
func sealCredentialBundleWithDiscordPass(serverPub string, accounts []credentialAccount, discordPass string) (string, error) {
	raw, err := json.Marshal(credentialBundle{Version: 1, Accounts: accounts, DiscordPass: strings.TrimSpace(discordPass)})
	if err != nil {
		return "", err
	}
	return sealCredentialBundleRaw(serverPub, raw)
}

func sealCredentialBundleRaw(serverPub string, plaintext []byte) (string, error) {
	pub, err := config.ParsePublicServicePublicKey(serverPub)
	if err != nil {
		return "", err
	}
	ephPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	sharedSecret, err := ephPriv.ECDH(pub)
	if err != nil {
		return "", err
	}
	ephPubBytes := ephPriv.PublicKey().Bytes()
	serverPubBytes := pub.Bytes()
	salt := make([]byte, 130)
	copy(salt[0:65], ephPubBytes)
	copy(salt[65:130], serverPubBytes)
	aesKey, err := hkdf.Key(sha256.New, sharedSecret, salt, vxe1KDFInfo, 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, vxe1NonceBytes)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	ciphertextWithTag := gcm.Seal(nil, iv, plaintext, []byte(vxe1AAD))
	packet := make([]byte, 0, vxe1PubKeyBytes+vxe1NonceBytes+len(ciphertextWithTag))
	packet = append(packet, ephPubBytes...)
	packet = append(packet, iv...)
	packet = append(packet, ciphertextWithTag...)
	return credentialBundlePrefix + base64.RawURLEncoding.EncodeToString(packet), nil
}
