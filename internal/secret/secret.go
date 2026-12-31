// Package secret 加密存进数据库的邮箱密码和 API 密钥。主密钥单独放在一个文件里，
// 光拿到数据库文件解不开。
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

const prefix = "enc:v1:"

type Box struct{ aead cipher.AEAD }

func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("主密钥必须是 32 字节，现在是 %d 字节", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead}, nil
}

func IsSealed(v string) bool { return strings.HasPrefix(v, prefix) }

// Seal 加密。name 是这个值的名字，一起参与校验，密文挪到别的名字下就解不开。
func (b *Box) Seal(name, plain string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return prefix + base64.RawStdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), []byte(name))), nil
}

func (b *Box) Open(name, sealed string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(sealed, prefix))
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("密文损坏")
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(name))
	if err != nil {
		return "", errors.New("解不开，主密钥不对或密文损坏")
	}
	return string(plain), nil
}

func decodeKey(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(key) != 32 {
		return nil, errors.New("主密钥要是 32 字节随机值的 base64，可以用 openssl rand -base64 32 生成")
	}
	return key, nil
}

// LoadKey 取主密钥：填了 fromEnv 就用它，否则读 path；文件不存在时，mayCreate 为真才新建。
// 库里已经有密文却找不到密钥文件时不能新建，否则旧密码全都解不开。
func LoadKey(fromEnv, path string, mayCreate bool) ([]byte, error) {
	if strings.TrimSpace(fromEnv) != "" {
		return decodeKey(fromEnv)
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		return decodeKey(string(raw))
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if !mayCreate {
		return nil, fmt.Errorf("数据库里有加密过的密码，但找不到主密钥文件 %s。请从备份里恢复这个文件，或用环境变量 MASTER_KEY 指定", path)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n"); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return key, err
}
