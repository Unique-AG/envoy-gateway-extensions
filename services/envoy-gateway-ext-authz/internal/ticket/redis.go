package ticket

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisStore keeps the records in Redis: SET NX EX stores a ticket once with its lifetime, GETDEL takes it once.
type RedisStore struct {
	client *redis.Client
}

// RedisConfig addresses one Redis server; every command is bounded by Timeout. The connection is TLS, verified against
// the CAs of CAFile (default the system roots) for the host of Addr, unless Plaintext is set.
type RedisConfig struct {
	Addr      string
	Password  string
	DB        int
	Timeout   time.Duration
	CAFile    string
	Plaintext bool
}

// NewRedisStore returns a store that connects on first use.
func NewRedisStore(cfg RedisConfig) (*RedisStore, error) {
	var tlsConfig *tls.Config
	if !cfg.Plaintext {
		var err error
		if tlsConfig, err = redisTLS(cfg); err != nil {
			return nil, err
		}
	}
	return &RedisStore{client: redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password,
		DB:           cfg.DB,
		Protocol:     2,
		TLSConfig:    tlsConfig,
		DialTimeout:  cfg.Timeout,
		ReadTimeout:  cfg.Timeout,
		WriteTimeout: cfg.Timeout,
		PoolTimeout:  cfg.Timeout,
		// A retry would double the wait on a dead store; the request is refused instead.
		MaxRetries:      -1,
		DisableIdentity: true,
	})}, nil
}

// redisTLS verifies the server certificate for the host of cfg.Addr against cfg.CAFile, or the system roots without one.
func redisTLS(cfg RedisConfig) (*tls.Config, error) {
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("parse the ticket store address: %w", err)
	}
	c := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read the ticket store CA file: %w", err)
		}
		c.RootCAs = x509.NewCertPool()
		if !c.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("the ticket store CA file %s holds no PEM certificate", cfg.CAFile)
		}
	}
	return c, nil
}

// Put implements Store.
func (s *RedisStore) Put(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	err := s.client.SetArgs(ctx, key, value, redis.SetArgs{Mode: "NX", TTL: ttl}).Err()
	switch {
	case errors.Is(err, redis.Nil):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("redis SET: %w", err)
	default:
		return true, nil
	}
}

// Take implements Store.
func (s *RedisStore) Take(ctx context.Context, key string) (string, bool, error) {
	value, err := s.client.GetDel(ctx, key).Result()
	switch {
	case errors.Is(err, redis.Nil):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("redis GETDEL: %w", err)
	default:
		return value, true, nil
	}
}

// Close closes the connections.
func (s *RedisStore) Close() error {
	if err := s.client.Close(); err != nil {
		return fmt.Errorf("close the ticket store: %w", err)
	}
	return nil
}
