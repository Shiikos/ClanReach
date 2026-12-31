package store

import (
	"context"
	"database/sql"
	"errors"

	"clanreach/internal/auth"
)

const providerCols = `id, key, name, kind, issuer, client_id, client_secret, scopes, auth_url, token_url, userinfo_url, subject_field, email_field, name_field, enabled`

func (s *Store) scanProvider(row interface{ Scan(...any) error }) (*auth.Provider, error) {
	var p auth.Provider
	if err := row.Scan(&p.ID, &p.Key, &p.Name, &p.Kind, &p.Issuer, &p.ClientID, &p.ClientSecret, &p.Scopes, &p.AuthURL, &p.TokenURL, &p.UserinfoURL,
		&p.SubjectField, &p.EmailField, &p.NameField, &p.Enabled); err != nil {
		return nil, err
	}
	var err error
	p.ClientSecret, err = s.openNamed("oauth_secret:"+p.Key, p.ClientSecret)
	return &p, err
}

// Providers 列出第三方登录的身份源。
func (s *Store) Providers(onlyEnabled bool) ([]*auth.Provider, error) {
	rows, err := s.db.Query(`SELECT `+providerCols+` FROM oauth_providers WHERE enabled OR NOT ? ORDER BY id`, onlyEnabled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*auth.Provider
	for rows.Next() {
		p, err := s.scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProviderByKey 取一个身份源；没有时返回 nil。
func (s *Store) ProviderByKey(key string) (*auth.Provider, error) {
	p, err := s.scanProvider(s.db.QueryRow(`SELECT `+providerCols+` FROM oauth_providers WHERE key = ?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// SaveProvider 按 Key 新建或更新。
func (s *Store) SaveProvider(ctx context.Context, tx *sql.Tx, p *auth.Provider) error {
	sec, err := s.sealNamed("oauth_secret:"+p.Key, p.ClientSecret)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO oauth_providers (key, name, kind, issuer, client_id, client_secret, scopes, auth_url, token_url, userinfo_url, subject_field, email_field, name_field, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET name = excluded.name, kind = excluded.kind, issuer = excluded.issuer, client_id = excluded.client_id, client_secret = excluded.client_secret,
			scopes = excluded.scopes, auth_url = excluded.auth_url, token_url = excluded.token_url, userinfo_url = excluded.userinfo_url,
			subject_field = excluded.subject_field, email_field = excluded.email_field, name_field = excluded.name_field, enabled = excluded.enabled`,
		p.Key, p.Name, p.Kind, p.Issuer, p.ClientID, sec, p.Scopes, p.AuthURL, p.TokenURL, p.UserinfoURL, p.SubjectField, p.EmailField, p.NameField, p.Enabled)
	return err
}
