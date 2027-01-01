package protocol

// 通用加解密原语库：netloom 全功能解密改写平台的能力底座。
// 仅使用 Go 标准库 + x/crypto，覆盖 RSA（含 512 位私有协议）、AES、DES/3DES、
// SM4、RC4、XOR、Hash/HMAC、PBKDF2，供原生处理器、协议描述层与 Goja 受限绑定共用。

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"hash"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

func PKCS7Pad(data []byte, blockSize int) []byte {
	if blockSize <= 0 {
		return data
	}
	n := blockSize - len(data)%blockSize
	out := make([]byte, len(data)+n)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(n)
	}
	return out
}

func PKCS7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || blockSize <= 0 || len(data)%blockSize != 0 {
		return nil, errors.New("pkcs7: invalid length")
	}
	n := int(data[len(data)-1])
	if n == 0 || n > blockSize || n > len(data) {
		return nil, errors.New("pkcs7: invalid padding")
	}
	for _, b := range data[len(data)-n:] {
		if int(b) != n {
			return nil, errors.New("pkcs7: invalid padding byte")
		}
	}
	return data[:len(data)-n], nil
}

func Hash(algo string, data []byte) ([]byte, error) {
	switch strings.ToLower(algo) {
	case "md5":
		s := md5.Sum(data)
		return s[:], nil
	case "sha1":
		s := sha1.Sum(data)
		return s[:], nil
	case "sha256":
		s := sha256.Sum256(data)
		return s[:], nil
	default:
		return nil, fmt.Errorf("unsupported hash: %s", algo)
	}
}

func HMACHash(algo string, key, data []byte) ([]byte, error) {
	var h hash.Hash
	switch strings.ToLower(algo) {
	case "md5":
		h = hmac.New(md5.New, key)
	case "sha1":
		h = hmac.New(sha1.New, key)
	case "sha256":
		h = hmac.New(sha256.New, key)
	default:
		return nil, fmt.Errorf("unsupported hmac: %s", algo)
	}
	h.Write(data)
	return h.Sum(nil), nil
}

func DeriveKey(algo, secret string, length int) []byte {
	if length <= 0 {
		length = 16
	}
	switch strings.ToLower(algo) {
	case "sha1":
		d := sha1.Sum([]byte(secret))
		return expandBytes(d[:], length)
	case "sha256":
		d := sha256.Sum256([]byte(secret))
		return expandBytes(d[:], length)
	case "pbkdf2":
		return pbkdf2.Key([]byte(secret), []byte("netloom"), 4096, length, sha256.New)
	default:
		d := md5.Sum([]byte(secret))
		return expandBytes(d[:], length)
	}
}

func expandBytes(in []byte, n int) []byte {
	if len(in) == 0 {
		return make([]byte, n)
	}
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, in...)
	}
	return out[:n]
}

func XORBytes(data, key []byte) []byte {
	if len(key) == 0 {
		return append([]byte(nil), data...)
	}
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[i] ^ key[i%len(key)]
	}
	return out
}

func RC4Bytes(data, key []byte) ([]byte, error) {
	c, err := rc4.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	c.XORKeyStream(out, data)
	return out, nil
}

func blockCipher(algo string, key []byte) (cipher.Block, int, error) {
	switch strings.ToLower(algo) {
	case "aes", "aes-cbc", "aes-ecb", "aes-gcm":
		bc, err := aes.NewCipher(key)
		return bc, aes.BlockSize, err
	case "des", "des-cbc":
		bc, err := des.NewCipher(key)
		return bc, des.BlockSize, err
	case "3des", "3des-cbc", "des-ede3-cbc":
		bc, err := des.NewTripleDESCipher(key)
		return bc, des.BlockSize, err
	case "sm4", "sm4-cbc", "sm4-ecb":
		bc, err := NewSM4Cipher(key)
		return bc, sm4BlockSize, err
	default:
		return nil, 0, fmt.Errorf("unsupported cipher: %s", algo)
	}
}

// SymmetricTransform 统一对称加解密：algo 支持 aes-cbc/aes-ecb/aes-gcm/des-cbc/3des-cbc/sm4-cbc/sm4-ecb/rc4/xor。
func SymmetricTransform(algo string, key, iv, data []byte, decrypt bool) ([]byte, error) {
	a := strings.ToLower(algo)
	switch a {
	case "xor":
		return XORBytes(data, key), nil
	case "rc4":
		return RC4Bytes(data, key)
	}
	bc, bs, err := blockCipher(a, key)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(a, "-gcm") {
		g, err := cipher.NewGCM(bc)
		if err != nil {
			return nil, err
		}
		if len(iv) < g.NonceSize() {
			return nil, errors.New("gcm: short nonce")
		}
		if decrypt {
			return g.Open(nil, iv[:g.NonceSize()], data, nil)
		}
		return g.Seal(nil, iv[:g.NonceSize()], data, nil), nil
	}
	if strings.HasSuffix(a, "-ecb") || a == "sm4" || a == "aes" {
		// ECB 模式（私有协议常见，无 IV）
		out := make([]byte, len(data))
		if decrypt {
			if len(data)%bs != 0 {
				return nil, errors.New("ecb: invalid length")
			}
			for i := 0; i < len(data); i += bs {
				bc.Decrypt(out[i:i+bs], data[i:i+bs])
			}
			return PKCS7Unpad(out, bs)
		}
		padded := PKCS7Pad(data, bs)
		out = make([]byte, len(padded))
		for i := 0; i < len(padded); i += bs {
			bc.Encrypt(out[i:i+bs], padded[i:i+bs])
		}
		return out, nil
	}
	// CBC 模式
	if len(iv) < bs {
		iv = expandBytes(iv, bs)
	}
	iv = iv[:bs]
	if decrypt {
		if len(data)%bs != 0 {
			return nil, errors.New("cbc: invalid length")
		}
		out := make([]byte, len(data))
		cipher.NewCBCDecrypter(bc, iv).CryptBlocks(out, data)
		return PKCS7Unpad(out, bs)
	}
	padded := PKCS7Pad(data, bs)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(bc, iv).CryptBlocks(out, padded)
	return out, nil
}

// --- RSA PKCS#1 v1.5（手写 big.Int，兼容 512 位私有协议密钥）---

type rsaPubDER struct {
	N *big.Int
	E int
}
type rsaPrivDER struct {
	Version int
	N       *big.Int
	E       int
	D       *big.Int
	P       *big.Int
	Q       *big.Int
}

func parseRSAPublicDER(der []byte) (*big.Int, int, error) {
	var spki struct {
		Algorithm asn1.RawValue
		BitString asn1.BitString
	}
	if _, err := asn1.Unmarshal(der, &spki); err == nil && len(spki.BitString.Bytes) > 0 {
		der = spki.BitString.Bytes
	}
	var pub rsaPubDER
	if _, err := asn1.Unmarshal(der, &pub); err != nil {
		return nil, 0, err
	}
	if pub.N == nil || pub.E <= 1 {
		return nil, 0, errors.New("rsa: invalid public key")
	}
	return pub.N, pub.E, nil
}

func parseRSAPrivateDER(der []byte) (*big.Int, *big.Int, error) {
	var pkcs8 struct {
		Version int
		Algo    asn1.RawValue
		Octets  []byte
	}
	if _, err := asn1.Unmarshal(der, &pkcs8); err == nil && len(pkcs8.Octets) > 0 {
		der = pkcs8.Octets
	}
	var priv rsaPrivDER
	if _, err := asn1.Unmarshal(der, &priv); err != nil {
		return nil, nil, err
	}
	if priv.N == nil || priv.D == nil {
		return nil, nil, errors.New("rsa: invalid private key")
	}
	return priv.N, priv.D, nil
}

func rsaRawOp(n, eOrD *big.Int, data []byte) ([]byte, error) {
	kb := (n.BitLen() + 7) / 8
	if len(data) != kb {
		return nil, fmt.Errorf("rsa: expected %d bytes, got %d", kb, len(data))
	}
	m := new(big.Int).SetBytes(data)
	if m.Cmp(n) >= 0 {
		return nil, errors.New("rsa: input exceeds modulus")
	}
	c := new(big.Int).Exp(m, eOrD, n)
	out := c.Bytes()
	if len(out) < kb {
		pad := make([]byte, kb-len(out))
		out = append(pad, out...)
	}
	return out, nil
}

func pkcs1Pad(data []byte, kb int) ([]byte, error) {
	if len(data) > kb-11 {
		return nil, fmt.Errorf("rsa: message too long for %d-byte key", kb)
	}
	out := make([]byte, kb)
	out[0], out[1] = 0x00, 0x02
	for i := 2; i < kb-len(data)-1; i++ {
		out[i] = 0xff
	}
	out[kb-len(data)-1] = 0x00
	copy(out[kb-len(data):], data)
	return out, nil
}

func pkcs1Unpad(em []byte) ([]byte, error) {
	if len(em) < 11 || em[0] != 0x00 || em[1] != 0x02 {
		return nil, errors.New("rsa: invalid pkcs1 padding")
	}
	i := 2
	for i < len(em) && em[i] != 0x00 {
		i++
	}
	if i >= len(em) || i < 10 {
		return nil, errors.New("rsa: invalid pkcs1 separator")
	}
	return em[i+1:], nil
}

func RSAEncryptPKCS1(derPub, data []byte) ([]byte, error) {
	n, e, err := parseRSAPublicDER(derPub)
	if err != nil {
		return nil, err
	}
	kb := (n.BitLen() + 7) / 8
	padded, err := pkcs1Pad(data, kb)
	if err != nil {
		return nil, err
	}
	return rsaRawOp(n, big.NewInt(int64(e)), padded)
}

func RSADecryptPKCS1(derPriv, data []byte) ([]byte, error) {
	n, d, err := parseRSAPrivateDER(derPriv)
	if err != nil {
		return nil, err
	}
	em, err := rsaRawOp(n, d, data)
	if err != nil {
		return nil, err
	}
	return pkcs1Unpad(em)
}

func RSASignPKCS1(derPriv, data []byte) ([]byte, error) {
	n, d, err := parseRSAPrivateDER(derPriv)
	if err != nil {
		return nil, err
	}
	kb := (n.BitLen() + 7) / 8
	// PKCS#1 v1.5 type-01 签名填充
	padded := make([]byte, kb)
	padded[0], padded[1] = 0x00, 0x01
	for i := 2; i < kb-len(data)-1; i++ {
		padded[i] = 0xff
	}
	padded[kb-len(data)-1] = 0x00
	copy(padded[kb-len(data):], data)
	return rsaRawOp(n, d, padded)
}

func RSAVerifyPKCS1(derPub, data, sig []byte) error {
	n, e, err := parseRSAPublicDER(derPub)
	if err != nil {
		return err
	}
	em, err := rsaRawOp(n, big.NewInt(int64(e)), sig)
	if err != nil {
		return err
	}
	kb := (n.BitLen() + 7) / 8
	expect := make([]byte, kb)
	expect[0], expect[1] = 0x00, 0x01
	for i := 2; i < kb-len(data)-1; i++ {
		expect[i] = 0xff
	}
	expect[kb-len(data)-1] = 0x00
	copy(expect[kb-len(data):], data)
	if !bytes.Equal(em, expect) {
		return errors.New("rsa: signature verification failed")
	}
	return nil
}

// Codec 负责字节与传输编码互转（base64/hex/raw）。
func CodecTransform(codec string, data []byte, decode bool) ([]byte, error) {
	switch strings.ToLower(codec) {
	case "", "raw", "identity":
		return data, nil
	case "base64":
		if decode {
			return base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		}
		return []byte(base64.StdEncoding.EncodeToString(data)), nil
	case "base64url":
		if decode {
			return base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(data)))
		}
		return []byte(base64.RawURLEncoding.EncodeToString(data)), nil
	case "hex":
		if decode {
			return hex.DecodeString(strings.TrimSpace(string(data)))
		}
		return []byte(hex.EncodeToString(data)), nil
	default:
		return nil, fmt.Errorf("unsupported codec: %s", codec)
	}
}
