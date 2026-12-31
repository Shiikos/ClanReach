package store

import (
	"fmt"

	"clanreach/internal/secret"
)

// secretKeys 是要加密存放的设置项。
var secretKeys = map[string]bool{
	KeySMTPPass: true, KeyIMAPPass: true,
	KeyDeepSeekAPIKey: true, KeyGeminiAPIKey: true, KeyVertexCredentials: true, KeyWritingAPIKey: true,
	KeySerperAPIKey: true, KeyTavilyAPIKey: true, KeyExaAPIKey: true, KeyDeepSeekSearchKey: true,
	KeyGooglePlacesAPIKey: true, KeyHunterAPIKey: true, KeyStoreLeadsAPIKey: true,
	"hideck_pass": true, "call_asr_key": true, "call_ai_key": true,
	clickSecretKey: true,
}

// IsSecretKey 告诉调用方这一项会不会加密。
func IsSecretKey(key string) bool { return secretKeys[key] }

// HasSealed 看库里有没有加密过的设置。
func (s *Store) HasSealed() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM app_settings WHERE value LIKE 'enc:v1:%')
		+ (SELECT COUNT(*) FROM mailboxes WHERE smtp_pass LIKE 'enc:v1:%' OR imap_pass LIKE 'enc:v1:%')
		+ (SELECT COUNT(*) FROM oauth_providers WHERE client_secret LIKE 'enc:v1:%')`).Scan(&n)
	return n > 0, err
}

// UseSecrets 开始用主密钥加解密，并把库里还是明文的密码和密钥加密。启动时调用一次。
func (s *Store) UseSecrets(box *secret.Box) error {
	s.box = box
	all, err := s.GetAllSettings() // 顺便确认主密钥对得上
	if err != nil {
		return err
	}
	if _, err := s.ActiveMailboxes(); err != nil {
		return err
	}
	changed := false
	for k := range secretKeys {
		v := all[k]
		if v == "" || v == Cleared {
			continue
		}
		var raw string
		if err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, k).Scan(&raw); err != nil {
			return err
		}
		if secret.IsSealed(raw) {
			continue
		}
		if err := s.SetSetting(k, v); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	// 覆盖掉旧明文留在空闲页和 WAL 里的痕迹。
	if _, err := s.db.Exec(`VACUUM`); err != nil {
		return err
	}
	_, err = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

func (s *Store) sealSetting(key, value string) (string, error) {
	if s.box == nil || !secretKeys[key] || value == "" || value == Cleared {
		return value, nil
	}
	return s.box.Seal(key, value)
}

func (s *Store) openSetting(key, value string) (string, error) {
	if !secretKeys[key] || !secret.IsSealed(value) {
		return value, nil
	}
	if s.box == nil {
		return "", fmt.Errorf("设置 %s 是加密的，但没有加载主密钥", key)
	}
	plain, err := s.box.Open(key, value)
	if err != nil {
		return "", fmt.Errorf("设置 %s %w", key, err)
	}
	return plain, nil
}
