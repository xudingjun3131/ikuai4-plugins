package protocol

// Goja 受限 crypto 绑定：只暴露纯计算原语（无 require / 网络 / 文件 / 进程），
// 让脚本可直接处理常见加密与签名重算，同时不扩大沙箱权限。

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/dop251/goja"
)

const maxJSCryptoInput = 4 << 20

func InstallJS(vm *goja.Runtime) error {
	if vm == nil {
		return errors.New("nil vm")
	}
	obj := vm.NewObject()
	toBytes := func(s, enc string) ([]byte, error) {
		if len(s) > maxJSCryptoInput {
			return nil, errors.New("crypto: input too large")
		}
		switch enc {
		case "base64":
			return base64.StdEncoding.DecodeString(s)
		case "hex":
			return hex.DecodeString(s)
		default:
			return []byte(s), nil
		}
	}
	b64 := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	hexs := func(b []byte) string { return hex.EncodeToString(b) }

	_ = obj.Set("b64encode", func(s string) string { return b64([]byte(s)) })
	_ = obj.Set("b64decode", func(s string) (string, error) {
		b, err := toBytes(s, "base64")
		return string(b), err
	})
	_ = obj.Set("hexencode", func(s string) string { return hexs([]byte(s)) })
	_ = obj.Set("hexdecode", func(s string) (string, error) {
		b, err := toBytes(s, "hex")
		return string(b), err
	})
	_ = obj.Set("md5", func(s string) string {
		b, _ := Hash("md5", []byte(s))
		return hexs(b)
	})
	_ = obj.Set("sha1", func(s string) string {
		b, _ := Hash("sha1", []byte(s))
		return hexs(b)
	})
	_ = obj.Set("sha256", func(s string) string {
		b, _ := Hash("sha256", []byte(s))
		return hexs(b)
	})
	_ = obj.Set("hmac", func(algo, key, data string) (string, error) {
		b, err := HMACHash(algo, []byte(key), []byte(data))
		return hexs(b), err
	})
	_ = obj.Set("deriveKey", func(secret string, length int) string {
		return hexs(DeriveKey("md5", secret, length))
	})
	_ = obj.Set("xor", func(data, key string) (string, error) {
		if len(data) > maxJSCryptoInput {
			return "", errors.New("crypto: input too large")
		}
		return string(XORBytes([]byte(data), []byte(key))), nil
	})
	_ = obj.Set("symmetric", func(algo, keyB64, ivB64, dataB64 string, decrypt bool) (string, error) {
		key, err := toBytes(keyB64, "base64")
		if err != nil {
			return "", err
		}
		iv, err := toBytes(ivB64, "base64")
		if err != nil {
			return "", err
		}
		data, err := toBytes(dataB64, "base64")
		if err != nil {
			return "", err
		}
		out, err := SymmetricTransform(algo, key, iv, data, decrypt)
		return b64(out), err
	})
	_ = obj.Set("rsaEncrypt", func(pubB64, dataB64 string) (string, error) {
		pub, err := toBytes(pubB64, "base64")
		if err != nil {
			return "", err
		}
		data, err := toBytes(dataB64, "base64")
		if err != nil {
			return "", err
		}
		out, err := RSAEncryptPKCS1(pub, data)
		return b64(out), err
	})
	_ = obj.Set("rsaDecrypt", func(privB64, dataB64 string) (string, error) {
		priv, err := toBytes(privB64, "base64")
		if err != nil {
			return "", err
		}
		data, err := toBytes(dataB64, "base64")
		if err != nil {
			return "", err
		}
		out, err := RSADecryptPKCS1(priv, data)
		return b64(out), err
	})
	_ = obj.Set("rsaSign", func(privB64, dataB64 string) (string, error) {
		priv, err := toBytes(privB64, "base64")
		if err != nil {
			return "", err
		}
		data, err := toBytes(dataB64, "base64")
		if err != nil {
			return "", err
		}
		out, err := RSASignPKCS1(priv, data)
		return b64(out), err
	})
	_ = obj.Set("version", "1.0")
	_ = obj.Set("algorithms", []string{
		"aes-cbc", "aes-ecb", "aes-gcm", "des-cbc", "3des-cbc", "sm4-cbc", "sm4-ecb",
		"rc4", "xor", "md5", "sha1", "sha256", "hmac-md5", "hmac-sha1", "hmac-sha256",
		"rsa-pkcs1v15",
	})
	return vm.Set("crypto", obj)
}

func MustInstallJS(vm *goja.Runtime) {
	if err := InstallJS(vm); err != nil {
		panic(fmt.Sprintf("protocol: install js bindings: %v", err))
	}
}
