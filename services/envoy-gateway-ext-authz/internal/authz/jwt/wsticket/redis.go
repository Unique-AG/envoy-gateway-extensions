package wsticket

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
	client redis.UniversalClient
}

// RedisConfig addresses one Redis endpoint (Addr) or a Redis Cluster (ClusterNodes, its seed nodes); every command is
// bounded by Timeout. The connection is TLS, verified against the CAs of CAFile (default the system roots) for the host
// each node is dialed at, unless Plaintext is set.
type RedisConfig struct {
	Addr         string
	ClusterNodes []string
	Username     string
	Password     string
	DB           int
	Timeout      time.Duration
	CAFile       string
	Plaintext    bool
}

// clusterRedirects bounds the MOVED and ASK redirects one command follows during a resharding or failover; the
// request's deadline bounds them too, and a command that runs out of either is refused.
const clusterRedirects = 3

// NewRedisStore returns a store that connects on first use.
func NewRedisStore(cfg RedisConfig) (*RedisStore, error) {
	var tlsConfig *tls.Config
	if !cfg.Plaintext {
		var err error
		if tlsConfig, err = redisTLS(cfg.CAFile); err != nil {
			return nil, err
		}
	}
	if len(cfg.ClusterNodes) > 0 {
		// Replica reads stay off (ReadOnly, RouteByLatency, RouteRandomly): a ticket is redeemed right after it is
		// minted, so it must be read from the primary that took the write.
		return &RedisStore{client: redis.NewClusterClient(&redis.ClusterOptions{
			Addrs:           cfg.ClusterNodes,
			Username:        cfg.Username,
			Password:        cfg.Password,
			Protocol:        2,
			TLSConfig:       tlsConfig,
			DialTimeout:     cfg.Timeout,
			ReadTimeout:     cfg.Timeout,
			WriteTimeout:    cfg.Timeout,
			PoolTimeout:     cfg.Timeout,
			MaxRedirects:    clusterRedirects,
			MaxRetries:      -1,
			DisableIdentity: true,
		})}, nil
	}
	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		return nil, fmt.Errorf("parse the ticket store address: %w", err)
	}
	return &RedisStore{client: redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Username:     cfg.Username,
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

// redisTLS verifies each server certificate against caFile, or the system roots without one. The server name stays
// empty, so crypto/tls checks every connection against the host it dials: the address, or each node of a cluster.
func redisTLS(caFile string) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile) //nolint:gosec // G304: the path is the operator's ticket.redisCaFile.
		if err != nil {
			return nil, fmt.Errorf("read the ticket store CA file: %w", err)
		}
		c.RootCAs = x509.NewCertPool()
		if !c.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("the ticket store CA file %s holds no PEM certificate", caFile)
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
