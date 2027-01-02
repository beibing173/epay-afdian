package main

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"golang.org/x/crypto/argon2"
)

// 控制并发内存开销。会话密钥仅在本进程持有，重启后旧会话失效。
var passwordSlots = make(chan struct{}, 2)
var sessionKey = randomBytes(32)

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func passwordDigest(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 32*1024, 1, 32)
}

func (ic *installConfig) protectPassword() error {
	if ic.AdminHash != "" {
		_, _, err := splitHash(ic.AdminHash)
		ic.AdminPass = ""
		return err
	}
	if ic.AdminPass == "" {
		return errors.New("缺少管理员密码")
	}
	passwordSlots <- struct{}{}
	defer func() { <-passwordSlots }()
	salt := randomBytes(16)
	enc := base64.RawStdEncoding
	ic.AdminHash = "argon2id-v1$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(passwordDigest(ic.AdminPass, salt))
	ic.AdminPass = ""
	return nil
}

func splitHash(encoded string) ([]byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	invalid := errors.New("管理员密码记录格式错误")
	if len(parts) != 3 || parts[0] != "argon2id-v1" {
		return nil, nil, invalid
	}
	salt, e := base64.RawStdEncoding.DecodeString(parts[1])
	digest, e2 := base64.RawStdEncoding.DecodeString(parts[2])
	if e != nil || e2 != nil || len(salt) != 16 || len(digest) != 32 {
		return nil, nil, invalid
	}
	return salt, digest, nil
}

func (s *server) checkAdmin(password string) bool {
	salt, digest, err := splitHash(s.getConfig().AdminHash)
	if err != nil {
		return false
	}
	select {
	case passwordSlots <- struct{}{}:
		defer func() { <-passwordSlots }()
	default:
		return false
	}
	return hmac.Equal(digest, passwordDigest(password, salt))
}

func (s *server) secureCookie(r *http.Request) bool {
	return r.TLS != nil || strings.HasPrefix(s.getConfig().SiteURL, "https://")
}
